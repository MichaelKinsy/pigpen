module github.com/MichaelKinsy/pigpen/pi-subagents

go 1.26.0

// PiG resolves this requirement to the version-matched staged SDK at build time.
require github.com/MichaelKinsy/PiG/extensions/sdk v0.9.0

require github.com/MichaelKinsy/pigpen/components/pitui v0.0.0-20261127053242-e22d636b8055

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/dlclark/regexp2 v1.12.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)
