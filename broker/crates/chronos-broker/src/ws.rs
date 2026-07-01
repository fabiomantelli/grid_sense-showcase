use axum::extract::ws::{Message, WebSocket};
use futures_util::sink::SinkExt;
use futures_util::stream::StreamExt;
use tokio::sync::broadcast;
use tracing::{info, warn};

use crate::frame::TelemetryFrame;

pub async fn handle_socket(socket: WebSocket, tx: broadcast::Sender<TelemetryFrame>) {
    let mut rx = tx.subscribe();
    let (mut sender, mut receiver) = socket.split();

    info!("WebSocket subscriber connected");

    let send_task = tokio::spawn(async move {
        loop {
            match rx.recv().await {
                Ok(frame) => {
                    let json = match serde_json::to_string(&frame) {
                        Ok(s) => s,
                        Err(e) => {
                            warn!("Serialization error: {e}");
                            continue;
                        }
                    };
                    if sender.send(Message::Text(json)).await.is_err() {
                        break;
                    }
                }
                Err(broadcast::error::RecvError::Lagged(n)) => {
                    warn!("WS subscriber lagged by {n} messages");
                }
                Err(broadcast::error::RecvError::Closed) => break,
            }
        }
    });

    while receiver.next().await.is_some() {}

    send_task.abort();
    info!("WebSocket subscriber disconnected");
}
