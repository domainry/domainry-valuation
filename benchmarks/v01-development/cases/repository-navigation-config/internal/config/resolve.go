package config

func Resolve(defaults, file, environment map[string]string) map[string]string {
	resolved := map[string]string{}
	apply(resolved, defaults, false)
	apply(resolved, environment, true)
	apply(resolved, file, false)
	return resolved
}

func apply(target, source map[string]string, skipBlank bool) {
	for key, value := range source {
		if skipBlank && value == "" {
			continue
		}
		target[normalizeKey(key)] = value
	}
}
