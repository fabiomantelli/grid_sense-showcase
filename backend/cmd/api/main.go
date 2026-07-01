package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/american-project/pmu-monitor/internal/api"
	"github.com/american-project/pmu-monitor/internal/store"
	"github.com/american-project/pmu-monitor/internal/streaming"
)

func main() {
	dbURL := os.Getenv("DB_URL")
	if dbURL == "" {
		dbURL = "postgres://pmu:pmu_secret@localhost:5432/pmudb"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	defer pool.Close()

	st := store.New(pool)

	// Create STTP client early so handlers can call UpdateSelectedSites.
	// Run() is a no-op when STTP_ADDR is unset.
	sttpClient := streaming.NewSttpClient(st)

	h := api.NewHandlers(st, sttpClient)

	// Start broker client only when explicitly configured (Rust grid-sense-broker is optional).
	// Pass hub.Broadcast so the client can emit online_mode_update messages directly.
	if os.Getenv("BROKER_WS_URL") != "" {
		go func() {
			hub := h.Hub()
			seen := make(map[string]bool)
			client := streaming.NewBrokerClient(hub.Broadcast, func(f streaming.TelemetryFrame) {
				// Auto-register station on first frame so event FK constraint is satisfied.
				if !seen[f.SiteID] {
					seen[f.SiteID] = true
					_ = st.UpsertStation(context.Background(), store.Station{
						ID: f.SiteID, Name: f.SiteID,
						Lat: f.Lat, Lon: f.Lon, Region: f.Region, Source: "broker",
					})
				}
				msg, err := marshalFreqUpdate(f)
				if err == nil {
					hub.Broadcast(msg)
				}
			})
			client.SetODMConcerningCallback(func(minZeta float64, sites []string, ts float64) {
				log.Printf("[auto_analysis] DMD alert (broker): minZeta=%.3f sites=%v", minZeta, sites)
				h.RunAutoAnalysis(sites, ts)
			})
			client.Run()
		}()
	}

	// Wire the WS hub as a sink, then start the STTP client.
	hub := h.Hub()
	sttpClient.AddSink(func(f streaming.TelemetryFrame) {
		msg, err := marshalFreqUpdate(f)
		if err == nil {
			hub.Broadcast(msg)
		}
	})

	// Online DMD sink: runs rank-1 streaming modal estimation on STTP frames
	// and broadcasts "online_mode_update" WebSocket messages in real time.
	// The onConcerning callback fires when ζ < 5 % after warmup, autonomously
	// triggering a full batch analysis to close the "no browser open" event gap.
	sttpClient.AddSink(streaming.NewODMSink(hub.Broadcast, func(minZeta float64, sites []string, ts float64) {
		log.Printf("[auto_analysis] DMD alert: minZeta=%.3f sites=%v", minZeta, sites)
		h.RunAutoAnalysis(sites, ts)
	}))

	// Event detection callback: fires when sustained Δfreq RMS exceeds 0.03 Hz.
	// Broadcasts "spectral_event" so the frontend can auto-trigger batch analysis.
	sttpClient.SetEventCallback(func(rmsHz float64, sites []string) {
		msg, err := json.Marshal(map[string]interface{}{
			"type":   "spectral_event",
			"rms_hz": rmsHz,
			"sites":  sites,
		})
		if err == nil {
			hub.Broadcast(msg)
		}
	})

	go sttpClient.Run()

	app := fiber.New(fiber.Config{
		AppName:   "Grid Sense API",
		BodyLimit: 50 * 1024 * 1024, // 50 MB — allow large historical STTP payloads
	})
	app.Use(logger.New())
	app.Use(cors.New())

	api.RegisterRoutes(app, h)

	log.Printf("Grid Sense API listening on :%s", port)
	log.Fatal(app.Listen(":" + port))
}

func marshalFreqUpdate(f streaming.TelemetryFrame) ([]byte, error) {
	return json.Marshal(map[string]interface{}{
		"type":       "freq_update",
		"station_id": f.SiteID,
		"freq_hz":    f.Freq,
		"vmag":       f.VMag,
		"lat":        f.Lat,
		"lon":        f.Lon,
		"region":     f.Region,
		"ts":         f.Ts,
	})
}
