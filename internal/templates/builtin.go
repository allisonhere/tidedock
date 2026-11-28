package templates

// Builtin returns the templates that ship with WhatTheDock. They are starting
// points, not hardened deployments: images track a major version or a stable
// tag rather than a digest, and every secret is left blank for the user to
// fill in (a template never pre-fills a password).
func Builtin() []Template {
	return []Template{
		{
			Title: "Nginx", Category: "Web server", Image: "nginx:alpine",
			Description: "Lightweight web server and reverse proxy serving a named volume of static files.",
			Ports:       []string{"8080:80"},
			Mounts:      []string{"nginx-html:/usr/share/nginx/html"},
		},
		{
			Title: "Whoami", Category: "Testing", Image: "traefik/whoami:latest",
			Description: "Tiny HTTP service that echoes request details; handy for checking ports and networking.",
			Ports:       []string{"8081:80"},
		},
		{
			Title: "Adminer", Category: "Database", Image: "adminer:latest",
			Description: "Web UI for PostgreSQL, MariaDB/MySQL, SQLite and more.",
			Ports:       []string{"8082:8080"},
		},
		{
			Title: "PostgreSQL", Category: "Database", Image: "postgres:16-alpine",
			Description: "PostgreSQL database with its data in a named volume.",
			Note:        "Set POSTGRES_PASSWORD before creating; the container will not start without it.",
			Ports:       []string{"5432:5432"},
			Mounts:      []string{"postgres-data:/var/lib/postgresql/data"},
			Env:         []EnvVar{{Name: "POSTGRES_PASSWORD", Label: "Superuser password"}},
		},
		{
			Title: "MariaDB", Category: "Database", Image: "mariadb:11",
			Description: "MariaDB (MySQL-compatible) database with its data in a named volume.",
			Note:        "Set MARIADB_ROOT_PASSWORD before creating.",
			Ports:       []string{"3306:3306"},
			Mounts:      []string{"mariadb-data:/var/lib/mysql"},
			Env:         []EnvVar{{Name: "MARIADB_ROOT_PASSWORD", Label: "Root password"}},
		},
		{
			Title: "Redis", Category: "Database", Image: "redis:7-alpine",
			Description: "In-memory key-value store with persistence to a named volume.",
			Ports:       []string{"6379:6379"},
			Mounts:      []string{"redis-data:/data"},
			Command:     "redis-server --save 60 1",
		},
		{
			Title: "MinIO", Category: "Storage", Image: "minio/minio:latest",
			Description: "S3-compatible object storage with a web console on port 9001.",
			Note:        "Set MINIO_ROOT_USER and MINIO_ROOT_PASSWORD (password at least 8 characters) before creating.",
			Ports:       []string{"9000:9000", "9001:9001"},
			Mounts:      []string{"minio-data:/data"},
			Command:     `server /data --console-address ":9001"`,
			Env:         []EnvVar{{Name: "MINIO_ROOT_USER", Label: "Admin user"}, {Name: "MINIO_ROOT_PASSWORD", Label: "Admin password"}},
		},
		{
			Title: "Grafana", Category: "Monitoring", Image: "grafana/grafana:latest",
			Description: "Dashboards and alerting. Default login is admin/admin; you are asked to change it on first sign-in.",
			Ports:       []string{"3000:3000"},
			Mounts:      []string{"grafana-data:/var/lib/grafana"},
		},
		{
			Title: "Prometheus", Category: "Monitoring", Image: "prom/prometheus:latest",
			Description: "Metrics collection and storage.",
			Note:        "Mount a prometheus.yml at /etc/prometheus/prometheus.yml to scrape your own targets.",
			Ports:       []string{"9090:9090"},
			Mounts:      []string{"prometheus-data:/prometheus"},
		},
		{
			Title: "Uptime Kuma", Category: "Monitoring", Image: "louislam/uptime-kuma:1",
			Description: "Self-hosted uptime monitor with notifications and status pages.",
			Ports:       []string{"3001:3001"},
			Mounts:      []string{"uptime-kuma-data:/app/data"},
		},
		{
			Title: "Vaultwarden", Category: "Security", Image: "vaultwarden/server:latest",
			Description: "Bitwarden-compatible password manager server.",
			Note:        "Browsers require HTTPS for the web vault; put it behind a TLS-terminating reverse proxy.",
			Ports:       []string{"8083:80"},
			Mounts:      []string{"vaultwarden-data:/data"},
		},
		{
			Title: "Jellyfin", Category: "Media", Image: "jellyfin/jellyfin:latest",
			Description: "Media server for movies, shows, music and photos.",
			Note:        "Add a bind mount for your media, for example /srv/media:/media:ro.",
			Ports:       []string{"8096:8096"},
			Mounts:      []string{"jellyfin-config:/config", "jellyfin-cache:/cache"},
		},
	}
}
