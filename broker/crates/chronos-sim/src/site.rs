use rand::rngs::SmallRng;
use rand::SeedableRng;
use serde_json;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::io::AsyncWriteExt;
use tokio::net::TcpStream;
use tokio::time::{interval, sleep};
use tracing::{error, info, warn};

use crate::signal::SignalGenerator;

/// Static metadata for a simulated PMU site.
#[derive(Clone)]
pub struct SiteMeta {
    pub site_id: String,
    pub lat: f64,
    pub lon: f64,
    pub region: String,
}

/// Simulated US grid sites distributed across NERC regions.
pub fn default_sites(n: usize) -> Vec<SiteMeta> {
    let all = vec![
        SiteMeta { site_id: "SITE-NE-01".into(), lat: 42.36, lon: -71.06, region: "NEISO".into() },
        SiteMeta { site_id: "SITE-SE-02".into(), lat: 33.75, lon: -84.39, region: "SERC".into() },
        SiteMeta { site_id: "SITE-MW-03".into(), lat: 41.88, lon: -87.63, region: "MISO".into() },
        SiteMeta { site_id: "SITE-TX-04".into(), lat: 30.27, lon: -97.74, region: "ERCOT".into() },
        SiteMeta { site_id: "SITE-SW-05".into(), lat: 33.45, lon: -112.07, region: "WECC".into() },
        SiteMeta { site_id: "SITE-NW-06".into(), lat: 47.61, lon: -122.33, region: "WECC".into() },
        SiteMeta { site_id: "SITE-CA-07".into(), lat: 37.77, lon: -122.42, region: "CAISO".into() },
        SiteMeta { site_id: "SITE-PJM-08".into(), lat: 39.95, lon: -75.17, region: "PJM".into() },
        SiteMeta { site_id: "SITE-SPP-09".into(), lat: 35.47, lon: -97.52, region: "SPP".into() },
        SiteMeta { site_id: "SITE-FL-10".into(), lat: 25.77, lon: -80.19, region: "FRCC".into() },
    ];
    all.into_iter().take(n).collect()
}

pub async fn run_site(meta: SiteMeta, broker_addr: String, rate_hz: u32, fault_prob: f64) {
    let period = Duration::from_secs_f64(1.0 / rate_hz as f64);
    let fault_prob_per_sample = fault_prob / rate_hz as f64;

    loop {
        // Connect to broker with retry
        let mut stream = loop {
            match TcpStream::connect(&broker_addr).await {
                Ok(s) => {
                    info!("Site '{}' connected to broker at {broker_addr}", meta.site_id);
                    break s;
                }
                Err(e) => {
                    warn!("Site '{}' broker connect failed: {e} — retrying in 2s", meta.site_id);
                    sleep(Duration::from_secs(2)).await;
                }
            }
        };

        let seed = meta.site_id.bytes().fold(0u64, |acc, b| acc.wrapping_add(b as u64));
        let rng = SmallRng::seed_from_u64(seed ^ SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos() as u64);
        let mut gen = SignalGenerator::new(rng, fault_prob_per_sample);

        let mut ticker = interval(period);
        let start = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs_f64();
        let mut t = 0.0_f64;

        loop {
            ticker.tick().await;

            let freq = gen.sample_freq(t);
            let vmag = gen.sample_vmag(freq);
            let vang = gen.sample_vang(t);
            let p = gen.sample_p();
            let q = gen.sample_q();
            let ts = start + t;

            let frame = serde_json::json!({
                "site_id": meta.site_id,
                "lat": meta.lat,
                "lon": meta.lon,
                "region": meta.region,
                "ts": ts,
                "freq": freq,
                "vmag": vmag,
                "vang": vang,
                "p": p,
                "q": q,
            });

            let mut line = frame.to_string();
            line.push('\n');

            if stream.write_all(line.as_bytes()).await.is_err() {
                error!("Site '{}' write failed — reconnecting", meta.site_id);
                break;
            }

            t += 1.0 / rate_hz as f64;
        }
    }
}
