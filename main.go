package main

import (
	"database/sql"
	"log"
	"net/http"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	_ "github.com/mattn/go-sqlite3"
)

var (
	db          *sql.DB
	gameManager *GameManager
)

func main() {
	// Initialize database
	initDB()
	defer db.Close()

	// Initialize game manager
	gameManager = NewGameManager()

	// Initialize Echo
	e := echo.New()
	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins:     []string{"*"}, // For testing; restrict in production
		AllowMethods:     []string{echo.GET, echo.POST, echo.PUT, echo.DELETE},
		AllowHeaders:     []string{echo.HeaderContentType, echo.HeaderAuthorization},
		AllowCredentials: true,
	}))

	// Routes
	e.GET("/", home)
	e.POST("/api/room/create", createRoom)
	e.GET("/api/room/:roomId", getRoomInfo)
	e.GET("/api/rooms", listRooms)
	e.GET("/ws/:roomId", handleWebSocket)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Start server - Use 0.0.0.0 for Render
	log.Printf("Server starting on :%s", port)
	e.Logger.Fatal(e.Start("0.0.0.0:" + port))
}

func home(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{
		"message": "Card Game Server",
		"version": "1.0.0",
	})
}

func createRoom(c echo.Context) error {
	var req struct {
		PlayerName string `json:"playerName"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid request"})
	}

	room := gameManager.CreateRoom()
	player := &Player{
		ID:   GenerateID(),
		Name: req.PlayerName,
	}

	room.AddPlayer(player)

	// Save room to database
	if err := saveRoomToDB(room); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to save room"})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"roomId":   room.ID,
		"playerId": player.ID,
		"message":  "Room created successfully",
	})
}

func getRoomInfo(c echo.Context) error {
	roomID := c.Param("roomId")
	room := gameManager.GetRoom(roomID)

	if room == nil {
		// Try to load from database
		room = loadRoomFromDB(roomID)
		if room == nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "Room not found"})
		}
		gameManager.AddRoom(room)
	}

	return c.JSON(http.StatusOK, room.ToJSON())
}

func listRooms(c echo.Context) error {
	rooms := gameManager.GetActiveRooms()
	return c.JSON(http.StatusOK, map[string]interface{}{
		"rooms": rooms,
	})
}

func initDB() {
	var err error
	db, err = sql.Open("sqlite3", "./cardgame.db")
	if err != nil {
		log.Fatal(err)
	}

	// Create tables
	createTables := `
	CREATE TABLE IF NOT EXISTS rooms (
		id TEXT PRIMARY KEY,
		state TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS players (
		id TEXT PRIMARY KEY,
		room_id TEXT,
		name TEXT,
		position INTEGER,
		FOREIGN KEY (room_id) REFERENCES rooms(id)
	);

	CREATE TABLE IF NOT EXISTS game_states (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		room_id TEXT,
		player_id TEXT,
		card_positions TEXT,
		revealed_positions TEXT,
		deck_remaining TEXT,
		current_turn TEXT,
		winner TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (room_id) REFERENCES rooms(id)
	);
	`

	if _, err = db.Exec(createTables); err != nil {
		log.Fatal(err)
	}
}
