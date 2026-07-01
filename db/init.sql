CREATE TABLE IF NOT EXISTS stations (
    id      TEXT PRIMARY KEY,
    name    TEXT NOT NULL,
    lat     DOUBLE PRECISION,
    lon     DOUBLE PRECISION,
    region  TEXT,
    source  TEXT
);

CREATE TABLE IF NOT EXISTS events (
    id                  SERIAL PRIMARY KEY,
    start_time          TIMESTAMPTZ NOT NULL,
    end_time            TIMESTAMPTZ,
    station_id          TEXT REFERENCES stations(id),
    source              TEXT,
    label               TEXT,
    severity            TEXT DEFAULT 'NORMAL',
    analysis_snapshot   JSONB
);
ALTER TABLE events ADD COLUMN IF NOT EXISTS analysis_snapshot JSONB;

CREATE TABLE IF NOT EXISTS mode_tracks (
    id          SERIAL PRIMARY KEY,
    event_id    INTEGER REFERENCES events(id) ON DELETE CASCADE,
    time_sec    DOUBLE PRECISION NOT NULL,
    freq_hz     DOUBLE PRECISION NOT NULL,
    zeta        DOUBLE PRECISION NOT NULL,
    amplitude   DOUBLE PRECISION,
    alert       TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_mode_event ON mode_tracks (event_id, time_sec);
