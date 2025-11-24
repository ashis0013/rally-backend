package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		// Allow all origins for testing
		return true
	},
	// Add these for better compatibility
	HandshakeTimeout: 10 * time.Second,
	ReadBufferSize:   1024,
	WriteBufferSize:  1024,
}

// WebSocketConn wraps a websocket connection
type WebSocketConn struct {
	conn   *websocket.Conn
	send   chan []byte
	room   *Room
	player *Player
}

// Message represents a WebSocket message
type Message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// handleWebSocket handles WebSocket connections
func handleWebSocket(c echo.Context) error {
	roomID := c.Param("roomId")
	playerID := c.QueryParam("playerId")

	if roomID == "" || playerID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Missing roomId or playerId"})
	}

	// Get room
	room := gameManager.GetRoom(roomID)
	if room == nil {
		// Try to load from database
		room = loadRoomFromDB(roomID)
		if room == nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "Room not found"})
		}
		gameManager.AddRoom(room)
	}

	// Find player
	var player *Player
	for _, p := range room.Players {
		if p.ID == playerID {
			player = p
			break
		}
	}

	if player == nil {
		// Check if room has space for a new player
		if len(room.Players) >= 2 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "Room is full"})
		}

		// Create new player
		playerName := c.QueryParam("playerName")
		if playerName == "" {
			playerName = "Player " + string(len(room.Players)+1)
		}

		player = &Player{
			ID:   playerID,
			Name: playerName,
		}

		if err := room.AddPlayer(player); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
	}

	// Upgrade to WebSocket
	ws, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
	if err != nil {
		return err
	}

	// Create WebSocket connection wrapper
	wsConn := &WebSocketConn{
		conn:   ws,
		send:   make(chan []byte, 256),
		room:   room,
		player: player,
	}

	player.websocket = wsConn
	player.IsConnected = true

	// Start goroutines for reading and writing
	go wsConn.writePump()
	go wsConn.readPump()

	// Send initial game state
	wsConn.sendGameState()

	// Notify other players
	wsConn.broadcastToRoom(Message{
		Type: "player_joined",
		Payload: mustMarshal(map[string]interface{}{
			"playerId":   player.ID,
			"playerName": player.Name,
		}),
	})

	return nil
}

// readPump handles incoming messages from the WebSocket
func (wsc *WebSocketConn) readPump() {
	defer func() {
		wsc.player.IsConnected = false
		wsc.conn.Close()

		// Notify other players
		wsc.broadcastToRoom(Message{
			Type: "player_disconnected",
			Payload: mustMarshal(map[string]interface{}{
				"playerId": wsc.player.ID,
			}),
		})
	}()

	for {
		var msg Message
		err := wsc.conn.ReadJSON(&msg)
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("WebSocket error: %v", err)
			}
			break
		}

		// Handle message based on type
		switch msg.Type {
		case "game_action":
			wsc.handleGameAction(msg.Payload)
		case "ping":
			wsc.sendMessage(Message{Type: "pong"})
		case "get_state":
			wsc.sendGameState()
		}
	}
}

// writePump handles outgoing messages to the WebSocket
func (wsc *WebSocketConn) writePump() {
	defer wsc.conn.Close()

	for {
		select {
		case message, ok := <-wsc.send:
			if !ok {
				wsc.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			wsc.conn.WriteMessage(websocket.TextMessage, message)
		}
	}
}

// handleGameAction processes game actions from players
func (wsc *WebSocketConn) handleGameAction(payload json.RawMessage) {
	var action GameAction
	if err := json.Unmarshal(payload, &action); err != nil {
		wsc.sendError("Invalid action format")
		return
	}

	if wsc.room.Game == nil {
		wsc.sendError("Game not started")
		return
	}

	// Process the turn
	result, err := wsc.room.Game.ProcessTurn(wsc.player.ID, action)
	if err != nil {
		wsc.sendError(err.Error())
		return
	}

	// Broadcast turn result to all players
	wsc.broadcastToRoom(Message{
		Type:    "turn_result",
		Payload: mustMarshal(result),
	})

	// Update game state for all players
	wsc.broadcastGameState()

	// Save game state to database
	saveGameStateToDB(wsc.room)
}

// sendGameState sends the current game state to the player
func (wsc *WebSocketConn) sendGameState() {
	state := wsc.getPlayerGameState()
	wsc.sendMessage(Message{
		Type:    "game_state",
		Payload: mustMarshal(state),
	})
}

// getPlayerGameState returns the game state visible to the player
func (wsc *WebSocketConn) getPlayerGameState() map[string]interface{} {
	state := map[string]interface{}{
		"roomId":   wsc.room.ID,
		"playerId": wsc.player.ID,
		"players":  []map[string]interface{}{},
	}

	// Add player info
	for i, p := range wsc.room.Players {
		playerInfo := map[string]interface{}{
			"id":          p.ID,
			"name":        p.Name,
			"isConnected": p.IsConnected,
			"position":    i,
		}

		// Only show cards and revealed status for the current player
		if p.ID == wsc.player.ID && wsc.room.Game != nil {
			cards := make([]interface{}, 10)
			for j, card := range p.Cards {
				if p.RevealedCards[j] && card != nil {
					cards[j] = card
				} else {
					cards[j] = map[string]bool{"hidden": true}
				}
			}
			playerInfo["cards"] = cards
			playerInfo["revealedCards"] = p.RevealedCards
		} else if wsc.room.Game != nil {
			// For opponent, only show revealed cards
			cards := make([]interface{}, 10)
			for j, card := range p.Cards {
				if p.RevealedCards[j] && card != nil {
					cards[j] = card
				} else {
					cards[j] = map[string]bool{"hidden": true}
				}
			}
			playerInfo["cards"] = cards
			playerInfo["revealedCards"] = p.RevealedCards
		}

		state["players"] = append(state["players"].([]map[string]interface{}), playerInfo)
	}

	// Add game info if game is active
	if wsc.room.Game != nil {
		gameInfo := map[string]interface{}{
			"state":           wsc.room.Game.State,
			"currentTurn":     wsc.room.Game.CurrentTurn,
			"deckRemaining":   len(wsc.room.Game.Deck),
			"discardPileSize": len(wsc.room.Game.DiscardPile),
		}

		// Show the last discarded card to all players
		if wsc.room.Game.LastDiscarded != nil {
			gameInfo["lastDiscarded"] = wsc.room.Game.LastDiscarded
		}

		// Show the last drawn card only to the current player
		if wsc.room.Game.LastDrawnCard != nil &&
			wsc.room.Game.Players[wsc.room.Game.CurrentTurn].ID == wsc.player.ID {
			gameInfo["lastDrawnCard"] = wsc.room.Game.LastDrawnCard
		}

		if wsc.room.Game.Winner != nil {
			gameInfo["winner"] = map[string]interface{}{
				"id":   wsc.room.Game.Winner.ID,
				"name": wsc.room.Game.Winner.Name,
			}
		}

		state["game"] = gameInfo
	}

	return state
}

// broadcastGameState sends game state to all players in the room
func (wsc *WebSocketConn) broadcastGameState() {
	for _, player := range wsc.room.Players {
		if player.websocket != nil && player.IsConnected {
			player.websocket.sendGameState()
		}
	}
}

// broadcastToRoom sends a message to all players in the room
func (wsc *WebSocketConn) broadcastToRoom(msg Message) {
	for _, player := range wsc.room.Players {
		if player.websocket != nil && player.IsConnected {
			player.websocket.sendMessage(msg)
		}
	}
}

// sendMessage sends a message to the WebSocket
func (wsc *WebSocketConn) sendMessage(msg Message) {
	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("Error marshaling message: %v", err)
		return
	}

	select {
	case wsc.send <- data:
	default:
		log.Printf("WebSocket send channel full, dropping message")
	}
}

// sendError sends an error message to the WebSocket
func (wsc *WebSocketConn) sendError(errMsg string) {
	wsc.sendMessage(Message{
		Type: "error",
		Payload: mustMarshal(map[string]string{
			"error": errMsg,
		}),
	})
}

// mustMarshal marshals data to JSON or panics
func mustMarshal(v interface{}) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return json.RawMessage(data)
}
