package pluginsdk

import "net/url"

// CleanWebLink is the address of a page for people to open. It keeps its query, which often says which page, but no setting in it that is a secret. An address with a user, or one that can't be read, is cleaned like any other.
func CleanWebLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return CleanAddress(raw, true)
	}
	return withoutSecretSettings(raw)
}
