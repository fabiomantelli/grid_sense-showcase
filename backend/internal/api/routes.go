package api

import (
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
)

func RegisterRoutes(app *fiber.App, h *Handlers) {
	app.Get("/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})

	v1 := app.Group("/api")
	v1.Get("/events", h.ListEvents)
	v1.Get("/events/:id/tracks", h.GetEventTracks)
	v1.Post("/analyze", h.Analyze)
	v1.Get("/stations", h.ListStations)
	v1.Post("/spectrogram", h.Spectrogram)
	v1.Get("/sites", h.ListSites)
	v1.Get("/freq/recent", h.GetRecentFreq)
	v1.Put("/sttp/sites", h.PatchSttpSites)
	v1.Post("/sttp/historical", h.SttpHistorical)
	v1.Post("/plsl", h.SourceLocation)
	v1.Post("/vmd", h.VMD)
	v1.Get("/config", h.GetConfig)
	v1.Post("/config/test", h.TestDataSource)
	v1.Put("/config/sttp", h.ReconnectSttp)

	// WebSocket upgrade
	app.Use("/ws", func(c *fiber.Ctx) error {
		if websocket.IsWebSocketUpgrade(c) {
			return c.Next()
		}
		return fiber.ErrUpgradeRequired
	})
	app.Get("/ws/realtime", websocket.New(h.RealtimeWS))
}
