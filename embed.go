// Package walrus содержит встроенные deploy-ассеты, которые нужны команде
// `walrus start` для работы из любого каталога без репозитория.
package walrus

import "embed"

//go:embed docker-compose.yml provisioning scenarios go.mod go.sum cmd internal
var Assets embed.FS
