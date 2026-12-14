// Package walrus содержит встроенные deploy-ассеты, которые нужны команде
// `walrus start` для работы из любого каталога без репозитория.
package walrus

import "embed"

//go:embed docker-compose.yml provisioning scenarios go.mod go.sum cmd internal
//go:embed assets/logo/walrus-app-icon.svg assets/logo/walrus-app-icon-512.png assets/logo/walrus-app-icon-1024.png
var Assets embed.FS
