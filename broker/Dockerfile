FROM rust:1.86-slim AS builder
WORKDIR /app
RUN apt-get update && apt-get install -y pkg-config libssl-dev && rm -rf /var/lib/apt/lists/*
COPY . .
RUN cargo build --release

FROM debian:bookworm-slim AS runtime
RUN apt-get update && apt-get install -y ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=builder /app/target/release/grid-sense-broker /usr/local/bin/grid-sense-broker
COPY --from=builder /app/target/release/grid-sense-sim /usr/local/bin/grid-sense-sim
EXPOSE 7070 7071
ENTRYPOINT ["grid-sense-broker"]
