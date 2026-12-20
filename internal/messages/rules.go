package messages

import "regexp"

// MaxName is the length limit of a name.
const MaxName = 64

var nameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// NameHelp says what a valid name looks like.
const NameHelp = "use lowercase letters, digits and single hyphens, 1 to 64 characters"

// ValidName reports whether name can name a tenant: lowercase letters, digits
// and single hyphens, 1 to 64 characters.
func ValidName(name string) bool {
	return len(name) <= MaxName && nameRE.MatchString(name)
}
