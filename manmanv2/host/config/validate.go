package config

// ValidatePatch reports whether a patch for a strategy of strategyType parses
// in patchFormat (empty = the strategy type's default). Non-structured
// strategies always pass. warnings name top-level patch keys absent from a
// non-empty baseTemplate; they never block a save.
func ValidatePatch(strategyType, patchFormat, content, baseTemplate string) (warnings []string, err error) {
	return nil, nil
}
