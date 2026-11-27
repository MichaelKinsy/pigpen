package guardrails

// boolPtr is a pointer to a literal, for the optional booleans a config or a
// rule carries: nil means "not set", which is what the config merge needs.
func boolPtr(v bool) *bool { return &v }
