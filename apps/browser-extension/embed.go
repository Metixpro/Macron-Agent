package browserext

import "embed"

//go:embed manifest.json background.js popup.html popup.js README.md
var Files embed.FS
