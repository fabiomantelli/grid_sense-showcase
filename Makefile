# grid_sense – comandos de desenvolvimento e produção
#
# Uso:
#   make dev    → sobe o stack completo com hot-reload (Vite + go run + broker + sim)
#   make prod   → sobe o stack de produção em background (imagens buildadas)
#   make down   → para e remove todos os containers do stack
#   make logs   → acompanha os logs em tempo real
#   make ps     → lista os containers e status
#
# Pré-requisito: GNU make (Linux/macOS nativo; Windows via WSL ou Git Bash)

DEV  = docker compose -f docker-compose.yml -f docker-compose.dev.yml
PROD = docker compose -f docker-compose.yml

.PHONY: dev prod down logs ps

dev:
	$(DEV) up --build

prod:
	$(PROD) up --build -d

down:
	docker compose down

logs:
	docker compose logs -f

ps:
	docker compose ps
