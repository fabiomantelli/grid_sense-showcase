use serde::{Deserialize, Serialize};

/// Telemetry frame sent by simulator/PMU clients over TCP (newline-delimited JSON).
/// Inspired by STTP (Streaming Telemetry Transport Protocol) semantics.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TelemetryFrame {
    pub site_id: String,
    pub lat: f64,
    pub lon: f64,
    pub region: String,
    /// Unix epoch seconds (f64 for sub-second resolution)
    pub ts: f64,
    /// Frequency in Hz
    pub freq: f64,
    /// Voltage magnitude in per-unit
    pub vmag: f64,
    /// Voltage angle in degrees
    pub vang: f64,
    /// Active power in MW
    pub p: f64,
    /// Reactive power in MVAR
    pub q: f64,
}
