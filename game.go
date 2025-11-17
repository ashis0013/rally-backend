package main

import (
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// Card represents a playing card
type Card struct {
	Suit  string `json:"suit"`
	Rank  string `json:"rank"`
	Value int    `json:"value"` // 1-10 for numbered cards, 11 for Jack, 12 for Queen, 13 for King
}

// Player represents a game player
type Player struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Cards         [10]*Card      `json:"cards"`         // Face-down cards in positions 1-10
	RevealedCards [10]bool       `json:"revealedCards"` // Track which positions are revealed
	IsConnected   bool           `json:"isConnected"`
	websocket     *WebSocketConn `json:"-"`
}

// Game represents a game instance
type Game struct {
	ID            string    `json:"id"`
	Players       []*Player `json:"players"`
	Deck          []*Card   `json:"deck"`
	DiscardPile   []*Card   `json:"discardPile"` // Pile of discarded cards
	CurrentTurn   int       `json:"currentTurn"` // 0 or 1 (player index)
	State         GameState `json:"state"`
	Winner        *Player   `json:"winner"`
	LastDrawnCard *Card     `json:"lastDrawnCard"`
	LastDiscarded *Card     `json:"lastDiscarded"` // Last card in discard pile
	mu            sync.RWMutex
}

type GameState string

const (
	StateWaiting  GameState = "waiting"
	StateStarted  GameState = "started"
	StateFinished GameState = "finished"
)

// Room represents a game room
type Room struct {
	ID      string    `json:"id"`
	Game    *Game     `json:"game"`
	Players []*Player `json:"players"`
	mu      sync.RWMutex
}

// GameManager manages all game rooms
type GameManager struct {
	rooms map[string]*Room
	mu    sync.RWMutex
}

// NewGameManager creates a new game manager
func NewGameManager() *GameManager {
	return &GameManager{
		rooms: make(map[string]*Room),
	}
}

// CreateRoom creates a new game room
func (gm *GameManager) CreateRoom() *Room {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	room := &Room{
		ID:      GenerateID(),
		Players: make([]*Player, 0, 2),
	}

	gm.rooms[room.ID] = room
	return room
}

// GetRoom retrieves a room by ID
func (gm *GameManager) GetRoom(roomID string) *Room {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	return gm.rooms[roomID]
}

// AddRoom adds an existing room to the manager
func (gm *GameManager) AddRoom(room *Room) {
	gm.mu.Lock()
	defer gm.mu.Unlock()

	gm.rooms[room.ID] = room
}

// GetActiveRooms returns all active rooms
func (gm *GameManager) GetActiveRooms() []map[string]interface{} {
	gm.mu.RLock()
	defer gm.mu.RUnlock()

	var rooms []map[string]interface{}
	for _, room := range gm.rooms {
		roomInfo := map[string]interface{}{
			"id":          room.ID,
			"playerCount": len(room.Players),
			"state":       "waiting",
		}
		if room.Game != nil {
			roomInfo["state"] = room.Game.State
		}
		rooms = append(rooms, roomInfo)
	}
	return rooms
}

// AddPlayer adds a player to the room
func (r *Room) AddPlayer(player *Player) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.Players) >= 2 {
		return fmt.Errorf("room is full")
	}

	r.Players = append(r.Players, player)

	// Start game if we have 2 players
	if len(r.Players) == 2 {
		r.StartGame()
	}

	return nil
}

// StartGame initializes and starts a new game
func (r *Room) StartGame() {
	r.Game = &Game{
		ID:          GenerateID(),
		Players:     r.Players,
		DiscardPile: make([]*Card, 0),
		CurrentTurn: 0,
		State:       StateStarted,
	}

	r.Game.InitializeDeck()
	r.Game.DealInitialCards()
}

// InitializeDeck creates and shuffles a standard 52-card deck
func (g *Game) InitializeDeck() {
	suits := []string{"hearts", "diamonds", "clubs", "spades"}
	ranks := []string{"A", "2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K"}

	g.Deck = make([]*Card, 0, 52)

	for _, suit := range suits {
		for i, rank := range ranks {
			value := i + 1
			if rank == "J" {
				value = 11
			} else if rank == "Q" {
				value = 12
			} else if rank == "K" {
				value = 13
			}

			g.Deck = append(g.Deck, &Card{
				Suit:  suit,
				Rank:  rank,
				Value: value,
			})
		}
	}

	// Shuffle deck
	rand.Seed(time.Now().UnixNano())
	rand.Shuffle(len(g.Deck), func(i, j int) {
		g.Deck[i], g.Deck[j] = g.Deck[j], g.Deck[i]
	})
}

// DealInitialCards deals 10 cards to each player
func (g *Game) DealInitialCards() {
	for _, player := range g.Players {
		for i := 0; i < 10; i++ {
			player.Cards[i] = g.DrawCard()
			player.RevealedCards[i] = false
		}
	}
}

// DrawCard draws a card from the deck
func (g *Game) DrawCard() *Card {
	// If deck is empty, reshuffle discard pile
	if len(g.Deck) == 0 && len(g.DiscardPile) > 0 {
		g.ReshuffleDiscardPile()
	}

	if len(g.Deck) == 0 {
		return nil
	}

	card := g.Deck[0]
	g.Deck = g.Deck[1:]
	return card
}

// ReshuffleDiscardPile reshuffles the discard pile into the deck
func (g *Game) ReshuffleDiscardPile() {
	// Keep the last discarded card visible
	if g.LastDiscarded != nil && len(g.DiscardPile) > 0 {
		g.DiscardPile = g.DiscardPile[:len(g.DiscardPile)-1]
	}

	// Move all cards from discard pile to deck
	g.Deck = g.DiscardPile
	g.DiscardPile = make([]*Card, 0)

	// Put back the last discarded card
	if g.LastDiscarded != nil {
		g.DiscardPile = append(g.DiscardPile, g.LastDiscarded)
	}

	// Shuffle the new deck
	rand.Shuffle(len(g.Deck), func(i, j int) {
		g.Deck[i], g.Deck[j] = g.Deck[j], g.Deck[i]
	})
}

// DiscardCard adds a card to the discard pile
func (g *Game) DiscardCard(card *Card) {
	g.DiscardPile = append(g.DiscardPile, card)
	g.LastDiscarded = card
}

// ProcessTurn processes a player's turn
func (g *Game) ProcessTurn(playerID string, action GameAction) (*TurnResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// Validate it's the player's turn
	currentPlayer := g.Players[g.CurrentTurn]
	if currentPlayer.ID != playerID {
		return nil, fmt.Errorf("not your turn")
	}

	result := &TurnResult{
		PlayerID: playerID,
		Actions:  []ActionResult{},
	}

	switch action.Type {
	case "draw_deck", "draw": // Support both old and new format
		// Draw a card from the deck
		drawnCard := g.DrawCard()
		if drawnCard == nil {
			return nil, fmt.Errorf("no cards left to draw")
		}

		g.LastDrawnCard = drawnCard

		// Check if it's a King or Queen
		if drawnCard.Value == 12 || drawnCard.Value == 13 {
			// Must discard it
			g.DiscardCard(drawnCard)
			result.Actions = append(result.Actions, ActionResult{
				Type:     "draw_wasted",
				Card:     drawnCard,
				Message:  fmt.Sprintf("Drew %s of %s - discarded!", drawnCard.Rank, drawnCard.Suit),
				TurnEnds: true,
			})
			g.LastDrawnCard = nil
			g.NextTurn()
		} else if drawnCard.Value == 11 {
			// Jack - joker card
			result.Actions = append(result.Actions, ActionResult{
				Type:     "draw_joker",
				Card:     drawnCard,
				Message:  "Drew a Jack! Choose a position to place it.",
				TurnEnds: false,
			})
		} else {
			// Numbered card - check if position is revealed
			position := drawnCard.Value - 1
			if currentPlayer.RevealedCards[position] {
				// Position already revealed - check if it's a Jack
				existingCard := currentPlayer.Cards[position]
				if existingCard != nil && existingCard.Value == 11 {
					// Can replace the Jack
					result.Actions = append(result.Actions, ActionResult{
						Type:     "can_replace_joker",
						Card:     drawnCard,
						Position: drawnCard.Value,
						Message:  fmt.Sprintf("Position %d has a Jack - you can replace it or discard", drawnCard.Value),
						TurnEnds: false,
					})
				} else {
					// Must discard
					g.DiscardCard(drawnCard)
					result.Actions = append(result.Actions, ActionResult{
						Type:     "must_discard",
						Card:     drawnCard,
						Message:  fmt.Sprintf("Position %d already revealed - discarded!", drawnCard.Value),
						TurnEnds: true,
					})
					g.LastDrawnCard = nil
					g.NextTurn()
				}
			} else {
				// Can place the card
				result.Actions = append(result.Actions, ActionResult{
					Type:     "draw_number",
					Card:     drawnCard,
					Position: drawnCard.Value,
					Message:  fmt.Sprintf("Drew %s - placing at position %d", drawnCard.Rank, drawnCard.Value),
					TurnEnds: false,
				})
			}
		}

	case "draw_discard":
		// Take the top card from discard pile
		if g.LastDiscarded == nil || len(g.DiscardPile) == 0 {
			return nil, fmt.Errorf("no cards in discard pile")
		}

		// Don't allow picking up face cards
		if g.LastDiscarded.Value >= 12 {
			return nil, fmt.Errorf("cannot pick up face cards from discard")
		}

		// Remove from discard pile
		drawnCard := g.DiscardPile[len(g.DiscardPile)-1]
		g.DiscardPile = g.DiscardPile[:len(g.DiscardPile)-1]
		if len(g.DiscardPile) > 0 {
			g.LastDiscarded = g.DiscardPile[len(g.DiscardPile)-1]
		} else {
			g.LastDiscarded = nil
		}

		g.LastDrawnCard = drawnCard

		// Process the drawn card
		if drawnCard.Value == 11 {
			// Jack from discard
			result.Actions = append(result.Actions, ActionResult{
				Type:     "pickup_joker",
				Card:     drawnCard,
				Message:  "Picked up Jack from discard! Choose where to place it.",
				TurnEnds: false,
			})
		} else if drawnCard.Value <= 10 {
			// Numbered card from discard
			position := drawnCard.Value - 1
			if currentPlayer.RevealedCards[position] {
				existingCard := currentPlayer.Cards[position]
				if existingCard != nil && existingCard.Value == 11 {
					result.Actions = append(result.Actions, ActionResult{
						Type:     "can_replace_joker",
						Card:     drawnCard,
						Position: drawnCard.Value,
						Message:  fmt.Sprintf("Picked up %s - can replace Jack at position %d", drawnCard.Rank, drawnCard.Value),
						TurnEnds: false,
					})
				} else {
					// Can't use it, must put it back
					g.DiscardCard(drawnCard)
					g.LastDrawnCard = nil
					return nil, fmt.Errorf("cannot use this card from discard pile")
				}
			} else {
				result.Actions = append(result.Actions, ActionResult{
					Type:     "pickup_number",
					Card:     drawnCard,
					Position: drawnCard.Value,
					Message:  fmt.Sprintf("Picked up %s - placing at position %d", drawnCard.Rank, drawnCard.Value),
					TurnEnds: false,
				})
			}
		}

	case "place":
		// Place a card at a specific position
		position := action.Position - 1 // Convert to 0-indexed
		if position < 0 || position >= 10 {
			return nil, fmt.Errorf("invalid position")
		}

		if g.LastDrawnCard == nil {
			return nil, fmt.Errorf("no card to place")
		}

		// Check if replacing a Jack
		existingCard := currentPlayer.Cards[position]
		if currentPlayer.RevealedCards[position] && existingCard.Value == 11 {
			// Replacing a Jack - the Jack becomes the new card to place
			currentPlayer.Cards[position] = g.LastDrawnCard
			g.LastDrawnCard = existingCard

			result.Actions = append(result.Actions, ActionResult{
				Type:     "replaced_joker",
				Card:     existingCard,
				Position: position + 1,
				Message:  "Replaced Jack! Now choose where to place the Jack.",
				TurnEnds: false,
			})
		} else {
			// Normal placement
			oldCard := currentPlayer.Cards[position]
			currentPlayer.Cards[position] = g.LastDrawnCard
			currentPlayer.RevealedCards[position] = true

			// Check what we revealed
			if oldCard.Value == 12 || oldCard.Value == 13 {
				// King or Queen - discard and end turn
				g.DiscardCard(oldCard)
				result.Actions = append(result.Actions, ActionResult{
					Type:     "swap_face",
					Card:     oldCard,
					Position: position + 1,
					Message:  fmt.Sprintf("Revealed %s of %s - discarded, turn ends!", oldCard.Rank, oldCard.Suit),
					TurnEnds: true,
				})
				g.LastDrawnCard = nil
				g.NextTurn()
			} else if oldCard.Value == 11 {
				// Jack - player chooses where to place it
				g.LastDrawnCard = oldCard
				result.Actions = append(result.Actions, ActionResult{
					Type:     "swap_joker",
					Card:     oldCard,
					Message:  "Revealed a Jack! Choose a position to place it.",
					TurnEnds: false,
				})
			} else {
				// Numbered card - continue with that position if not revealed
				nextPosition := oldCard.Value - 1
				if currentPlayer.RevealedCards[nextPosition] {
					// Check if it's a Jack that can be replaced
					nextCard := currentPlayer.Cards[nextPosition]
					if nextCard != nil && nextCard.Value == 11 {
						g.LastDrawnCard = oldCard
						result.Actions = append(result.Actions, ActionResult{
							Type:     "can_replace_joker",
							Card:     oldCard,
							Position: oldCard.Value,
							Message:  fmt.Sprintf("Revealed %s - position %d has a Jack that can be replaced or discard", oldCard.Rank, oldCard.Value),
							TurnEnds: false,
						})
					} else {
						// Position already revealed - discard and end turn
						g.DiscardCard(oldCard)
						result.Actions = append(result.Actions, ActionResult{
							Type:     "swap_revealed",
							Card:     oldCard,
							Position: nextPosition + 1,
							Message:  fmt.Sprintf("Position %d already revealed - discarded, turn ends!", oldCard.Value),
							TurnEnds: true,
						})
						g.LastDrawnCard = nil
						g.NextTurn()
					}
				} else {
					// Continue chain
					g.LastDrawnCard = oldCard
					result.Actions = append(result.Actions, ActionResult{
						Type:     "swap_continue",
						Card:     oldCard,
						Position: oldCard.Value,
						Message:  fmt.Sprintf("Revealed %s - continuing to position %d", oldCard.Rank, oldCard.Value),
						TurnEnds: false,
					})
				}
			}
		}

	case "discard":
		// Player chooses to discard the current card
		if g.LastDrawnCard == nil {
			return nil, fmt.Errorf("no card to discard")
		}

		g.DiscardCard(g.LastDrawnCard)
		result.Actions = append(result.Actions, ActionResult{
			Type:     "discarded",
			Card:     g.LastDrawnCard,
			Message:  fmt.Sprintf("Discarded %s of %s", g.LastDrawnCard.Rank, g.LastDrawnCard.Suit),
			TurnEnds: true,
		})
		g.LastDrawnCard = nil
		g.NextTurn()
	}

	// Check for winner
	if g.CheckWinner(currentPlayer) {
		g.State = StateFinished
		g.Winner = currentPlayer
		result.GameOver = true
		result.Winner = currentPlayer.ID
	}

	return result, nil
}

// CheckWinner checks if a player has won
func (g *Game) CheckWinner(player *Player) bool {
	for _, revealed := range player.RevealedCards {
		if !revealed {
			return false
		}
	}
	return true
}

// NextTurn switches to the next player's turn
func (g *Game) NextTurn() {
	g.CurrentTurn = (g.CurrentTurn + 1) % 2
	g.LastDrawnCard = nil
}

// ToJSON converts room to JSON-friendly format
func (r *Room) ToJSON() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()

	data := map[string]interface{}{
		"id":      r.ID,
		"players": r.Players,
	}

	if r.Game != nil {
		data["game"] = map[string]interface{}{
			"id":            r.Game.ID,
			"state":         r.Game.State,
			"currentTurn":   r.Game.CurrentTurn,
			"deckRemaining": len(r.Game.Deck),
			"discardPile":   len(r.Game.DiscardPile),
		}

		if r.Game.Winner != nil {
			data["game"].(map[string]interface{})["winner"] = r.Game.Winner.ID
		}

		if r.Game.LastDiscarded != nil {
			data["game"].(map[string]interface{})["lastDiscarded"] = r.Game.LastDiscarded
		}
	}

	return data
}

// GameAction represents a player action
type GameAction struct {
	Type     string `json:"type"`     // "draw_deck", "draw_discard", "place", "discard"
	Position int    `json:"position"` // For placing cards
}

// ActionResult represents the result of an action
type ActionResult struct {
	Type     string `json:"type"`
	Card     *Card  `json:"card"`
	Position int    `json:"position"`
	Message  string `json:"message"`
	TurnEnds bool   `json:"turnEnds"`
}

// TurnResult represents the complete result of a turn
type TurnResult struct {
	PlayerID string         `json:"playerId"`
	Actions  []ActionResult `json:"actions"`
	GameOver bool           `json:"gameOver"`
	Winner   string         `json:"winner,omitempty"`
}

// GenerateID generates a unique ID
func GenerateID() string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 8)
	for i := range b {
		b[i] = charset[rand.Intn(len(charset))]
	}
	return string(b)
}

