package swagger

import "embed"

// Embeds all files in doc/swagger (including subdirectories), avoiding build
// errors when no generated Swagger/OpenAPI artifacts are present yet.
//
//go:embed all:*
var FS embed.FS
