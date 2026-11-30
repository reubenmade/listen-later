module listenlater

go 1.26.0

require golang.org/x/image v0.44.0

require golang.org/x/text v0.40.0 // indirect

require (
	github.com/reubenmade/kobo-pkm/kit v0.0.0
	golang.org/x/crypto/x509roots/fallback v0.0.0-20261123192653-4dc4fb521066
)

replace github.com/reubenmade/kobo-pkm/kit => ../kit
