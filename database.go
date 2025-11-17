package main

import (
	"database/sql"
	"encoding/json"
	"log"
	"time"
)

// saveRoomToDB saves a room to the database
func saveRoomToDB(room *Room) error {
	room.mu.RLock()
	defer room.mu.RUnlock()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Save or update room
	_, err = tx.Exec(`
		INSERT INTO rooms (id, state, created_at, updated_at) 
		VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			state = excluded.state,
			updated_at = excluded.updated_at
	`, room.ID, StateWaiting, time.Now(), time.Now())

	if err != nil {
		return err
	}

	// Save players
	for i, player := range room.Players {
		_, err = tx.Exec(`
			INSERT INTO players (id, room_id, name, position)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				name = excluded.name,
				position = excluded.position
		`, player.ID, room.ID, player.Name, i)

		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

// saveGameStateToDB saves the current game state to the database
func saveGameStateToDB(room *Room) error {
	if room.Game == nil {
		return nil
	}

	room.mu.RLock()
	game := room.Game
	room.mu.RUnlock()

	game.mu.RLock()
	defer game.mu.RUnlock()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Update room state
	_, err = tx.Exec(`
		UPDATE rooms SET state = ?, updated_at = ?
		WHERE id = ?
	`, game.State, time.Now(), room.ID)

	if err != nil {
		return err
	}

	// Save game state for each player
	for _, player := range game.Players {
		// Serialize card positions
		cardPositions, err := json.Marshal(player.Cards)
		if err != nil {
			return err
		}

		// Serialize revealed positions
		revealedPositions, err := json.Marshal(player.RevealedCards)
		if err != nil {
			return err
		}

		// Serialize remaining deck
		deckRemaining, err := json.Marshal(game.Deck)
		if err != nil {
			return err
		}

		winnerID := ""
		if game.Winner != nil {
			winnerID = game.Winner.ID
		}

		_, err = tx.Exec(`
			INSERT INTO game_states (
				room_id, player_id, card_positions, 
				revealed_positions, deck_remaining, 
				current_turn, winner, created_at
			)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, room.ID, player.ID, string(cardPositions),
			string(revealedPositions), string(deckRemaining),
			game.Players[game.CurrentTurn].ID, winnerID, time.Now())

		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

// loadRoomFromDB loads a room from the database
func loadRoomFromDB(roomID string) *Room {
	// Query room
	var state string
	var createdAt, updatedAt time.Time

	err := db.QueryRow(`
		SELECT state, created_at, updated_at 
		FROM rooms WHERE id = ?
	`, roomID).Scan(&state, &createdAt, &updatedAt)

	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("Error loading room: %v", err)
		}
		return nil
	}

	room := &Room{
		ID:      roomID,
		Players: make([]*Player, 0),
	}

	// Load players
	rows, err := db.Query(`
		SELECT id, name, position 
		FROM players WHERE room_id = ?
		ORDER BY position
	`, roomID)

	if err != nil {
		log.Printf("Error loading players: %v", err)
		return room
	}
	defer rows.Close()

	for rows.Next() {
		var player Player
		var position int

		if err := rows.Scan(&player.ID, &player.Name, &position); err != nil {
			log.Printf("Error scanning player: %v", err)
			continue
		}

		room.Players = append(room.Players, &player)
	}

	// If game was started, load the latest game state
	if state != string(StateWaiting) && len(room.Players) == 2 {
		game := loadGameStateFromDB(roomID, room.Players)
		if game != nil {
			room.Game = game
		}
	}

	return room
}

// loadGameStateFromDB loads the latest game state from the database
func loadGameStateFromDB(roomID string, players []*Player) *Game {
	// Get the latest game state
	rows, err := db.Query(`
		SELECT player_id, card_positions, revealed_positions, 
		       deck_remaining, current_turn, winner
		FROM game_states 
		WHERE room_id = ?
		ORDER BY created_at DESC
		LIMIT 2
	`, roomID)

	if err != nil {
		log.Printf("Error loading game state: %v", err)
		return nil
	}
	defer rows.Close()

	game := &Game{
		ID:      GenerateID(),
		Players: players,
		State:   StateStarted,
	}

	var currentTurnID, winnerID string
	var deckData string

	for rows.Next() {
		var playerID string
		var cardPositions, revealedPositions string

		err := rows.Scan(&playerID, &cardPositions, &revealedPositions,
			&deckData, &currentTurnID, &winnerID)

		if err != nil {
			log.Printf("Error scanning game state: %v", err)
			continue
		}

		// Find the player
		var player *Player
		for _, p := range players {
			if p.ID == playerID {
				player = p
				break
			}
		}

		if player == nil {
			continue
		}

		// Deserialize card positions
		var cards [10]*Card
		if err := json.Unmarshal([]byte(cardPositions), &cards); err == nil {
			player.Cards = cards
		}

		// Deserialize revealed positions
		var revealed [10]bool
		if err := json.Unmarshal([]byte(revealedPositions), &revealed); err == nil {
			player.RevealedCards = revealed
		}
	}

	// Deserialize deck
	var deck []*Card
	if err := json.Unmarshal([]byte(deckData), &deck); err == nil {
		game.Deck = deck
	}

	// Set current turn
	for i, player := range players {
		if player.ID == currentTurnID {
			game.CurrentTurn = i
			break
		}
	}

	// Set winner if game is finished
	if winnerID != "" {
		for _, player := range players {
			if player.ID == winnerID {
				game.Winner = player
				game.State = StateFinished
				break
			}
		}
	}

	return game
}

// cleanupOldRooms removes inactive rooms from memory
func cleanupOldRooms() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			gameManager.mu.Lock()

			for roomID, room := range gameManager.rooms {
				room.mu.RLock()
				hasConnectedPlayer := false
				for _, player := range room.Players {
					if player.IsConnected {
						hasConnectedPlayer = true
						break
					}
				}
				room.mu.RUnlock()

				// Remove room if no players connected for more than 5 minutes
				if !hasConnectedPlayer {
					delete(gameManager.rooms, roomID)
					log.Printf("Cleaned up inactive room: %s", roomID)
				}
			}

			gameManager.mu.Unlock()
		}
	}
}

// init starts background tasks
func init() {
	go cleanupOldRooms()
}
