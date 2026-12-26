FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /tech-news ./cmd/tech-news

FROM node:22-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    bubblewrap ca-certificates git openssh-client python3 tzdata && rm -rf /var/lib/apt/lists/*
RUN npm install --global @openai/codex@0.180.0 && npm cache clean --force
COPY --from=build /tech-news /usr/local/bin/tech-news
COPY docker/daily_reports.py docker/start.sh /opt/tech-news/
COPY docker/ssh_config /etc/ssh/ssh_config.d/10-tech-news.conf
COPY docker/github_known_hosts /etc/ssh/tech-news-known-hosts
RUN chmod 755 /opt/tech-news/*.sh && install -d -o node -g node /state /codex
ENV CODEX_HOME=/codex GIT_TERMINAL_PROMPT=0 TZ=Asia/Tokyo PYTHONUNBUFFERED=1
USER node
ENTRYPOINT ["/opt/tech-news/start.sh"]
