package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

type Station struct {
	ID     string
	Name   string
	Lat    float64
	Lon    float64
	Region string
	Source string
}

type Event struct {
	ID        int       `json:"id"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	StationID string    `json:"station_id"`
	Source    string    `json:"source"`
	Label     string    `json:"label"`
	Severity  string    `json:"severity"`
}

type ModeTrack struct {
	EventID   int
	TimeSec   float64
	FreqHz    float64
	Zeta      float64
	Amplitude float64
	Alert     string
}

func (s *Store) UpsertStation(ctx context.Context, st Station) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO stations (id, name, lat, lon, region, source)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, lat=EXCLUDED.lat,
		lon=EXCLUDED.lon, region=EXCLUDED.region, source=EXCLUDED.source`,
		st.ID, st.Name, st.Lat, st.Lon, st.Region, st.Source)
	return err
}

func (s *Store) InsertEvent(ctx context.Context, e Event) (int, error) {
	var id int
	err := s.pool.QueryRow(ctx, `
		INSERT INTO events(start_time,end_time,station_id,source,label,severity)
		VALUES($1,$2,NULLIF($3,''),$4,$5,$6) RETURNING id`,
		e.StartTime, e.EndTime, e.StationID, e.Source, e.Label, e.Severity).Scan(&id)
	return id, err
}

func (s *Store) InsertModeTracks(ctx context.Context, tracks []ModeTrack) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, t := range tracks {
		_, err := tx.Exec(ctx, `
			INSERT INTO mode_tracks(event_id,time_sec,freq_hz,zeta,amplitude,alert)
			VALUES($1,$2,$3,$4,$5,$6)`,
			t.EventID, t.TimeSec, t.FreqHz, t.Zeta, t.Amplitude, t.Alert)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ReplaceModeTracks deletes existing tracks for the event then inserts the new set,
// so re-running EDMD on the same event replaces rather than accumulates.
func (s *Store) ReplaceModeTracks(ctx context.Context, eventID int, tracks []ModeTrack) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM mode_tracks WHERE event_id = $1`, eventID); err != nil {
		return err
	}
	for _, t := range tracks {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mode_tracks(event_id,time_sec,freq_hz,zeta,amplitude,alert)
			VALUES($1,$2,$3,$4,$5,$6)`,
			t.EventID, t.TimeSec, t.FreqHz, t.Zeta, t.Amplitude, t.Alert,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ListEventsFilter controls which events are returned by ListEventsFiltered.
type ListEventsFilter struct {
	From     *time.Time // inclusive lower bound on start_time
	To       *time.Time // inclusive upper bound on start_time
	Severity string     // "LOW_DAMP" | "UNSTABLE" | "" (any)
	Limit    int        // max rows; default 200
}

// ListEventsFiltered applies optional date-range and severity filters.
// All parameters are optional; omit to return the most recent Limit events.
func (s *Store) ListEventsFiltered(ctx context.Context, f ListEventsFilter) ([]Event, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}

	var args []interface{}
	var clauses []string
	idx := 1

	if f.From != nil {
		clauses = append(clauses, fmt.Sprintf("start_time >= $%d", idx))
		args = append(args, *f.From)
		idx++
	}
	if f.To != nil {
		clauses = append(clauses, fmt.Sprintf("start_time <= $%d", idx))
		args = append(args, *f.To)
		idx++
	}
	if f.Severity != "" {
		clauses = append(clauses, fmt.Sprintf("severity = $%d", idx))
		args = append(args, f.Severity)
		idx++
	}
	args = append(args, f.Limit)

	q := `SELECT id,start_time,end_time,COALESCE(station_id,''),source,COALESCE(label,''),severity FROM events`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += fmt.Sprintf(" ORDER BY start_time DESC LIMIT $%d", idx)

	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]Event, 0)
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.StartTime, &e.EndTime, &e.StationID, &e.Source, &e.Label, &e.Severity); err != nil {
			return events, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// ListEvents returns the most recent limit events, unfiltered.
func (s *Store) ListEvents(ctx context.Context, limit int) ([]Event, error) {
	return s.ListEventsFiltered(ctx, ListEventsFilter{Limit: limit})
}

// SaveAnalysisSnapshot persists the full multi-method analysis result as JSONB.
// Called after InsertEvent / ReplaceModeTracks so the event always carries
// the complete snapshot (all methods, Welch peaks, mode shapes, CI bounds).
func (s *Store) SaveAnalysisSnapshot(ctx context.Context, eventID int, snapshot []byte) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE events SET analysis_snapshot = $1 WHERE id = $2`, snapshot, eventID)
	return err
}

// GetAnalysisSnapshot returns the raw JSONB bytes for an event, or nil when
// the event pre-dates the snapshot feature (fall back to mode_tracks clustering).
func (s *Store) GetAnalysisSnapshot(ctx context.Context, eventID int) ([]byte, error) {
	var data []byte
	err := s.pool.QueryRow(ctx,
		`SELECT analysis_snapshot FROM events WHERE id = $1`, eventID).Scan(&data)
	return data, err
}

func (s *Store) ListModeTracks(ctx context.Context, eventID int) ([]ModeTrack, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id,time_sec,freq_hz,zeta,amplitude,alert
		FROM mode_tracks WHERE event_id = $1 ORDER BY time_sec`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tracks := make([]ModeTrack, 0)
	for rows.Next() {
		var t ModeTrack
		if err := rows.Scan(&t.EventID, &t.TimeSec, &t.FreqHz, &t.Zeta, &t.Amplitude, &t.Alert); err != nil {
			return tracks, err
		}
		tracks = append(tracks, t)
	}
	return tracks, rows.Err()
}

// UpdateEventEndTime extends the end_time of an ongoing ACTIVE event.
// Called on every HEARTBEAT and CHANGE action so the operator can see
// how long the mode has been present without waiting for clearance.
func (s *Store) UpdateEventEndTime(ctx context.Context, eventID int, endTime time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE events SET end_time=$1 WHERE id=$2`, endTime, eventID)
	return err
}

// EscalateEventSeverity promotes a LOW_DAMP event to UNSTABLE when the
// damping ratio crosses below zero. The condition (severity != 'UNSTABLE')
// is in the query so concurrent calls are idempotent.
func (s *Store) EscalateEventSeverity(ctx context.Context, eventID int) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE events SET severity='UNSTABLE' WHERE id=$1 AND severity!='UNSTABLE'`, eventID)
	return err
}

// CloseEvent finalises a cleared event: sets the definitive end_time and
// rewrites the label with the total oscillation duration, e.g.
// "0.31 Hz LOW_DAMP (1h23m)".
func (s *Store) CloseEvent(ctx context.Context, eventID int, endTime time.Time, label string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE events SET end_time=$1, label=$2 WHERE id=$3`, endTime, label, eventID)
	return err
}

func (s *Store) ListStations(ctx context.Context) ([]Station, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,name,lat,lon,region,source FROM stations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stations := make([]Station, 0)
	for rows.Next() {
		var st Station
		if err := rows.Scan(&st.ID, &st.Name, &st.Lat, &st.Lon, &st.Region, &st.Source); err != nil {
			return stations, err
		}
		stations = append(stations, st)
	}
	return stations, rows.Err()
}
