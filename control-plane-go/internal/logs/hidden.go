package logs

import "regexp"

// referenceError matches, in Go and in ClickHouse, the system lines that say
// why a variable's reference did not resolve: they name other services of the
// project and their variables. The start is enough, for a line that was cut.
const referenceError = `^\[error\] Variable \S+ references |\[(unknown|unresolved)_reference\]$`

var referenceErrorRE = regexp.MustCompile(referenceError)

// HiddenReferenceError is what such a line says to somebody who may not see
// the project.
const HiddenReferenceError = "[error] A reference in this service's variables could not be resolved. Check the references in Variables. [reference_error]"

// HideReference returns e without the names a reference error has.
func HideReference(e Entry) Entry {
	if e.Source == "system" && referenceErrorRE.MatchString(e.Message) {
		e.Message = HiddenReferenceError
	}
	return e
}
