use dashmap::DashMap;
use serde::Serialize;
use std::sync::Arc;
use std::time::Instant;

#[derive(Debug, Clone, Serialize)]
pub struct SiteInfo {
    pub site_id: String,
    pub lat: f64,
    pub lon: f64,
    pub region: String,
    pub last_freq: f64,
    pub frame_count: u64,
    #[serde(skip)]
    pub connected_at: Instant,
    pub connected_since_secs: u64,
}

pub type Registry = Arc<DashMap<String, SiteInfo>>;

pub fn new_registry() -> Registry {
    Arc::new(DashMap::new())
}

impl SiteInfo {
    pub fn new(site_id: String, lat: f64, lon: f64, region: String, freq: f64) -> Self {
        let connected_at = Instant::now();
        Self {
            site_id,
            lat,
            lon,
            region,
            last_freq: freq,
            frame_count: 1,
            connected_at,
            connected_since_secs: 0,
        }
    }

    pub fn update(&mut self, freq: f64) {
        self.last_freq = freq;
        self.frame_count += 1;
        self.connected_since_secs = self.connected_at.elapsed().as_secs();
    }
}
