mod frame;
mod registry;
mod tcp;
mod ws;

use axum::extract::State;
use axum::routing::get;
use axum::{Json, Router};
use tokio::sync::broadcast;
use tracing::info;

use frame::TelemetryFrame;
use registry::{new_registry, Registry};

#[derive(Clone)]
struct AppState {
    tx: broadcast::Sender<TelemetryFrame>,
    registry: Registry,
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            std::env::var("RUST_LOG").unwrap_or_else(|_| "grid_sense_broker=info".into()),
        )
        .init();

    let tcp_addr = std::env::var("TCP_ADDR").unwrap_or_else(|_| "0.0.0.0:7070".into());
    let http_addr = std::env::var("HTTP_ADDR").unwrap_or_else(|_| "0.0.0.0:7071".into());

    let (tx, _) = broadcast::channel::<TelemetryFrame>(4096);
    let registry = new_registry();

    // Spawn TCP telemetry listener
    let tcp_tx = tx.clone();
    let tcp_registry = registry.clone();
    tokio::spawn(async move {
        if let Err(e) = tcp::run_tcp_server(&tcp_addr, tcp_tx, tcp_registry).await {
            tracing::error!("TCP server error: {e}");
        }
    });

    let state = AppState {
        tx,
        registry,
    };

    let app = Router::new()
        .route("/ws/stream", get(ws_stream_handler))
        .route("/sites", get(sites_handler))
        .route("/health", get(health_handler))
        .with_state(state)
        .layer(tower_http::cors::CorsLayer::permissive());

    info!("Grid Sense Broker HTTP/WS on {http_addr}");
    let listener = tokio::net::TcpListener::bind(&http_addr).await.unwrap();
    axum::serve(listener, app).await.unwrap();
}

async fn ws_stream_handler(
    ws: axum::extract::ws::WebSocketUpgrade,
    State(state): State<AppState>,
) -> axum::response::Response {
    ws.on_upgrade(move |socket| ws::handle_socket(socket, state.tx))
}

async fn sites_handler(State(state): State<AppState>) -> Json<Vec<registry::SiteInfo>> {
    let sites: Vec<_> = state
        .registry
        .iter()
        .map(|entry| {
            let mut s = entry.value().clone();
            s.connected_since_secs = s.connected_at.elapsed().as_secs();
            s
        })
        .collect();
    Json(sites)
}

async fn health_handler() -> Json<serde_json::Value> {
    Json(serde_json::json!({"status": "ok", "service": "grid-sense-broker"}))
}
