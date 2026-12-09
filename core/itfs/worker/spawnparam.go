package worker

// SpawnParam describes one spawn parameter a worker type accepts. It is the
// neutral shape the app registry projects onto so the host worker can document
// (spawn.<type> discover) and pre-validate spawn params without importing the
// app's registry.
type SpawnParam struct {
	Name     string
	Type     string // "string"|"number"|"boolean"|"array"|"object"; "" = undocumented
	Required bool
	Default  string
	Group    string // display category (identity/model/budget/collaboration/...)
	Secret   bool
}
