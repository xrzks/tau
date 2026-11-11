package tool

import (
	"os"
	"strings"
)

// keepEnvVar names the credentials a command is allowed to see anyway.
const keepEnvVar = "TAU_BASH_ENV"

// secretSuffixes mark the variable names that hold a credential. A command the
// model runs never needs DEEPSEEK_API_KEY, and the environment is the one place a
// prompt-injected command finds it without knowing where to look.
var secretSuffixes = []string{
	"_API_KEY", "_APIKEY", "_TOKEN", "_SECRET", "_SECRET_KEY", "_ACCESS_KEY",
	"_PRIVATE_KEY", "_PASSWORD", "_PASSWD", "_CREDENTIALS",
}

// childEnv returns environ without the variables that look like credentials,
// except the ones TAU_BASH_ENV names.
func childEnv(environ []string) []string {
	keep := make(map[string]bool)
	for _, name := range strings.Fields(os.Getenv(keepEnvVar)) {
		keep[name] = true
	}

	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if secretName(name) && !keep[name] {
			continue
		}
		out = append(out, kv)
	}

	return out
}

// secretName reports whether a variable name looks like it holds a credential.
func secretName(name string) bool {
	upper := "_" + strings.ToUpper(name)
	for _, suffix := range secretSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}

	return false
}
