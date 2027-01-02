FROM node:22-bookworm-slim AS web-build
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM node:22-bookworm-slim AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
    bubblewrap ca-certificates git openssh-client python3 tzdata && rm -rf /var/lib/apt/lists/*
RUN npm install --global @openai/codex@0.180.0 && npm cache clean --force
COPY tech_news /opt/tech-news/tech_news
COPY docker/daily_reports.py docker/start.sh /opt/tech-news/
COPY docker/ssh_config /etc/ssh/ssh_config.d/10-tech-news.conf
COPY docker/github_known_hosts /etc/ssh/tech-news-known-hosts
RUN chmod 755 /opt/tech-news/*.sh && install -d -o node -g node /state /codex
ENV PYTHONPATH=/opt/tech-news CODEX_HOME=/codex GIT_TERMINAL_PROMPT=0 TZ=Asia/Tokyo PYTHONUNBUFFERED=1
USER node
ENTRYPOINT ["/opt/tech-news/start.sh"]

FROM runtime AS web-editor
COPY --from=web-build /web/dist /opt/tech-news/web-dist
