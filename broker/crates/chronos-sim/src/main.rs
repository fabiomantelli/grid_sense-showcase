mod signal;
mod site;

use clap::Parser;
use tracing::info;

#[derive(Parser, Debug)]
#[command(name = "grid-sense-sim", about = "Synthetic PMU telemetry simulator for Grid Sense")]
struct Args {
    /// Number of simulated PMU sites to stream (max 10)
    #[arg(long, default_value_t = 6)]
    sites: usize,

    /// Broker TCP address
    #[arg(long, default_value = "127.0.0.1:7070")]
    broker: String,

    /// Sample rate in Hz (frames per second per site)
    #[arg(long, default_value_t = 30)]
    rate: u32,

    /// Probability of a fault event per second per site
    #[arg(long, default_value_t = 0.001)]
    fault_prob: f64,
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            std::env::var("RUST_LOG").unwrap_or_else(|_| "grid_sense_sim=info".into()),
        )
        .init();

    let args = Args::parse();
    let n_sites = args.sites.min(10);

    info!(
        "Grid Sense Sim starting: {n_sites} sites → {} @ {}Hz",
        args.broker, args.rate
    );

    let metas = site::default_sites(n_sites);
    let mut handles = Vec::new();

    for meta in metas {
        let broker = args.broker.clone();
        let rate = args.rate;
        let fault_prob = args.fault_prob;
        handles.push(tokio::spawn(async move {
            site::run_site(meta, broker, rate, fault_prob).await;
        }));
    }

    // Wait for all site tasks (they run forever unless connection permanently fails)
    futures::future::join_all(handles).await;
}
