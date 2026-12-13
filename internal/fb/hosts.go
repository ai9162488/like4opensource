package fb

// Hosts holds the Facebook base URLs (scheme + host, no trailing slash).
// Every request URL is built from these so tests can point a Session at an
// httptest server.
type Hosts struct {
	Graph, GraphBeta, WWW, Mobile string
}

// DefaultHosts are the real Facebook endpoints.
var DefaultHosts = Hosts{
	Graph:     "https://graph.facebook.com",
	GraphBeta: "https://graph.beta.facebook.com",
	WWW:       "https://www.facebook.com",
	Mobile:    "https://mobile.facebook.com",
}
