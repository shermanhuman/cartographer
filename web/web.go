// Package web embeds the browser UI served by `cartographer serve`.
package web

import "embed"

// FS holds index.html, the ES modules, styles, icons (with their license) and
// the vendored Mapleset brand files (tokens, fonts with their licences, favicon).
//
//go:embed index.html *.js *.css assets brand ICON-LICENSE.txt ICON-NOTICE.txt
var FS embed.FS
