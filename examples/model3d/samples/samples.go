// Package samples provides the same editable build specifications to the
// offline command and Agent Lab.
package samples

import _ "embed"

// Rocket is a multicolour assembly of independent closed parts.
//
//go:embed rocket.json
var Rocket string

// Flange is one sampled solid with a stepped bore and six bolt holes.
//
//go:embed flange.json
var Flange string

// Vase combines hollow and solid profile sections with arrays.
//
//go:embed vase.json
var Vase string
