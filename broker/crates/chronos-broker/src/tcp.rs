use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::net::TcpListener;
use tokio::sync::broadcast;
use tracing::{error, info, warn};

use crate::frame::TelemetryFrame;
use crate::registry::{Registry, SiteInfo};

pub async fn run_tcp_server(
    addr: &str,
    tx: broadcast::Sender<TelemetryFrame>,
    registry: Registry,
) -> anyhow::Result<()> {
    let listener = TcpListener::bind(addr).await?;
    info!("TCP telemetry listener on {addr}");

    loop {
        let (socket, peer) = match listener.accept().await {
            Ok(v) => v,
            Err(e) => {
                error!("TCP accept error: {e}");
                continue;
            }
        };
        info!("New TCP connection from {peer}");

        let tx = tx.clone();
        let registry = registry.clone();

        tokio::spawn(async move {
            let reader = BufReader::new(socket);
            let mut lines = reader.lines();

            while let Ok(Some(line)) = lines.next_line().await {
                let frame: TelemetryFrame = match serde_json::from_str(&line) {
                    Ok(f) => f,
                    Err(e) => {
                        warn!("Malformed frame from {peer}: {e}");
                        continue;
                    }
                };

                // Update site registry
                registry
                    .entry(frame.site_id.clone())
                    .and_modify(|s| s.update(frame.freq))
                    .or_insert_with(|| {
                        info!("Site '{}' connected (region={})", frame.site_id, frame.region);
                        SiteInfo::new(
                            frame.site_id.clone(),
                            frame.lat,
                            frame.lon,
                            frame.region.clone(),
                            frame.freq,
                        )
                    });

                // Broadcast to all WebSocket subscribers (ignore lag errors)
                let _ = tx.send(frame);
            }

            info!("TCP connection from {peer} closed");
        });
    }
}
