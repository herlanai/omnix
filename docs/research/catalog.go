// Package catalog supplies the pinned research sample used by the offline CLI.
package catalog

import _ "embed"

//go:embed agents.csv
var content string

func CSV() string { return content }
