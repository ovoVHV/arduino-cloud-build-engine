package boards

import "testing"

func TestOptionsSchemaMatchesValidator(t *testing.T) {
	const minimalSketch = "void setup() {}\nvoid loop() {}\n"
	for _, fqbn := range SupportedFQBNs() {
		menus, presets := OptionsSchema(fqbn)
		spec, _ := Lookup(fqbn)
		if spec.ArchPool == PoolAVR {
			if len(menus) != 0 || len(presets) != 0 {
				t.Fatalf("expected no options schema for AVR %s", fqbn)
			}
			continue
		}
		if len(menus) == 0 {
			t.Fatalf("expected non-empty options schema for %s", fqbn)
		}
		for _, m := range menus {
			if m.Default == "" {
				t.Fatalf("%s menu %s missing default value", fqbn, m.Key)
			}
			hasDefault := false
			for _, ch := range m.Choices {
				if ch.Value == m.Default {
					hasDefault = true
				}
				if _, err := ValidateAndNormalize(fqbn, map[string]string{m.Key: ch.Value}, minimalSketch, nil); err != nil {
					t.Errorf("schema choice %s %s=%s rejected by validator: %v", fqbn, m.Key, ch.Value, err)
				}
			}
			if !hasDefault {
				t.Errorf("%s menu %s default %q not present in choices", fqbn, m.Key, m.Default)
			}
		}
		for _, p := range presets {
			if _, err := ValidateAndNormalize(fqbn, p.Options, minimalSketch, nil); err != nil {
				t.Errorf("preset %s (%s) rejected by validator: %v", fqbn, p.ID, err)
			}
		}
	}
}
