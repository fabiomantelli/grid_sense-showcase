FROM node:20-alpine AS builder
WORKDIR /app
COPY package*.json ./
# --include=dev ensures devDependencies (tsc, vite) are installed even when
# NODE_ENV=production is set in the host environment.
RUN npm ci --include=dev
COPY . .
# Sub-path prefix for production (e.g. /grid_sense/). Defaults to / for local.
# Passed directly to `vite build --base` to avoid any process.env/loadEnv ambiguity.
ARG VITE_BASE_PATH=/
RUN npx tsc -b && npx vite build --base=${VITE_BASE_PATH}

FROM nginx:alpine AS production
COPY --from=builder /app/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
