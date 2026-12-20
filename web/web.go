package web

import "embed"

// app is the web client; the rest are files it loads by fixed URL.
//
//go:embed favicon.png app studio-dist caramel-dist hls.min.js fonts jassub
var Files embed.FS
