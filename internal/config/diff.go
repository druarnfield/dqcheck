package config

// DiffChecks compares old and new check slices and returns the names of
// added, removed, and modified checks.
func DiffChecks(old, new []Check) (added, removed, modified []string) {
	oldMap := make(map[string]Check, len(old))
	for _, c := range old {
		oldMap[c.Name] = c
	}

	newMap := make(map[string]Check, len(new))
	for _, c := range new {
		newMap[c.Name] = c
	}

	for name, nc := range newMap {
		oc, exists := oldMap[name]
		if !exists {
			added = append(added, name)
			continue
		}
		if checkChanged(oc, nc) {
			modified = append(modified, name)
		}
	}

	for name := range oldMap {
		if _, exists := newMap[name]; !exists {
			removed = append(removed, name)
		}
	}

	return added, removed, modified
}

func checkChanged(a, b Check) bool {
	return a.Schedule != b.Schedule ||
		a.Query != b.Query ||
		a.Type != b.Type ||
		a.Connection != b.Connection ||
		a.Severity != b.Severity ||
		a.Operator != b.Operator ||
		a.Expected != b.Expected ||
		a.Timeout != b.Timeout ||
		a.Distribution != b.Distribution ||
		a.Description != b.Description
}
