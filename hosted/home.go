package hosted

import (
	"html/template"
	"net/http"
)

var homePage = template.Must(template.New("home").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>RMIA Platform MCP server</title>
<style>
body { margin: 0; font-family: "IBM Plex Sans", system-ui, sans-serif; background: #f4f4f4; color: #161616; }
header { background: #161616; color: #ffffff; padding: .875rem 1rem; font-size: .875rem; font-weight: 600; }
main { max-width: 36rem; margin: 10vh auto; padding: 2rem; background: #ffffff; border-top: 4px solid #0f62fe; }
h1 { font-size: 1.25rem; font-weight: 600; margin: 0 0 1rem; }
p { line-height: 1.5; margin: 0 0 1rem; }
code { display: block; font-family: "IBM Plex Mono", monospace; background: #f4f4f4; padding: .75rem 1rem; margin: 0 0 1rem; overflow-wrap: anywhere; }
a { color: #0f62fe; }
a:hover { color: #0043ce; }
a:focus-visible { outline: 2px solid #0f62fe; outline-offset: 2px; }
</style>
</head>
<body>
<header>RMIA Platform</header>
<main>
<h1>MCP server</h1>
<p>This address is for the application of an AI agent, which reaches RMIA Platform through it with your account. Add it to the application as an MCP server:</p>
<code>{{.Endpoint}}</code>
<p>The application then sends you to sign in. It can do what your account can in the console, and nothing more.</p>
<p><a href="{{.Platform}}">Open the console</a></p>
</main>
</body>
</html>`))

func home(endpoint, platform string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		_ = homePage.Execute(w, map[string]string{"Endpoint": endpoint, "Platform": platform})
	}
}
