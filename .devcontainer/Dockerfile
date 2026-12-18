# Entwicklungs-Image: Go 1.26 (wie go.mod und Produktions-Dockerfile) und opencode in fester Version.
# Node.js 22 kommt über das Dev-Container-Feature in devcontainer.json.
FROM mcr.microsoft.com/devcontainers/go:2-1

# opencode V2; zum Aktualisieren hier die Version erhöhen und Container neu bauen.
# Mindestens 2.2.x: ältere Versionen ignorieren die Policies in opencode.jsonc.
ARG OPENCODE_VERSION=2.2.5

RUN apt-get update \
    && apt-get install -y --no-install-recommends make jq sqlite3 \
    && rm -rf /var/lib/apt/lists/*

# Docker-in-Docker: Das Feature stellt iptables auf legacy um, der Host-Kernel
# hat aber nur nftables. Ohne diese Einstellung startet dockerd nicht.
RUN mkdir -p /etc/docker \
    && echo '{ "firewall-backend": "nftables" }' > /etc/docker/daemon.json

USER vscode

RUN curl -fsSL https://opencode.ai/v2/install \
    | bash -s -- --version "${OPENCODE_VERSION}" --no-modify-path

# Verzeichnisse vorab als vscode anlegen: Named Volumes übernehmen beim ersten
# Start Inhalt und Besitzer aus dem Image, Bind-Mounts legen sonst root-eigene
# Elternverzeichnisse an.
RUN mkdir -p /home/vscode/.local/share/opencode /home/vscode/.config/opencode

USER root

# Symlink statt ENV PATH: Login-Shells (wie VS Code sie nutzt) setzen den PATH
# über /etc/profile zurück.
RUN ln -s /home/vscode/.opencode/bin/opencode /usr/local/bin/opencode
