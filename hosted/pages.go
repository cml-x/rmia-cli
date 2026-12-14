package hosted

import (
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The pages a person sees follow the sign-in pages of the platform: a white card on gray, the
// brand on the left, what is asked on the right.
var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="{{.Lang}}"{{if .Theme}} class="{{.Theme}}"{{end}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<meta name="color-scheme" content="light dark">
<link rel="icon" type="image/svg+xml" href="` + iconPath + `">
<title>{{.Title}}</title>
<style>
:root { --ground: #e0e0e0; --card: #ffffff; --ink: #161616; --soft: #525252; --faint: #6f6f6f; --field: #f4f4f4; --edge: #8d8d8d; --hover: #e8e8e8; --blue: #0f62fe; --mark: #0f62fe; --focus: #0f62fe; }
:root.dark { --ground: #161616; --card: #262626; --ink: #f4f4f4; --soft: #c6c6c6; --faint: #a8a8a8; --field: #393939; --edge: #6f6f6f; --hover: #393939; --mark: #78a9ff; --focus: #ffffff; }
@media (prefers-color-scheme: dark) { :root:not(.light) { --ground: #161616; --card: #262626; --ink: #f4f4f4; --soft: #c6c6c6; --faint: #a8a8a8; --field: #393939; --edge: #6f6f6f; --hover: #393939; --mark: #78a9ff; --focus: #ffffff; } }
* { box-sizing: border-box; }
body { margin: 0; min-height: 100vh; display: flex; flex-direction: column; align-items: center; justify-content: center; padding: 1rem; font-family: "IBM Plex Sans", system-ui, -apple-system, "Segoe UI", sans-serif; font-size: 14px; background: var(--ground); color: var(--ink); }
.card { width: 100%; max-width: 948px; background: var(--card); display: flex; flex-wrap: wrap; align-items: center; padding: 3rem; gap: 3rem; }
.brand { flex: 1 1 min(18rem, 100%); min-width: 0; }
.brand svg { display: block; width: 144px; height: auto; margin: 0 0 2rem; fill: none; stroke: var(--ink); stroke-width: 2; }
.brand svg .tile { fill: var(--card); }
.brand svg .ink { fill: var(--ink); stroke: none; }
.brand svg .node { fill: var(--mark); stroke: none; }
.brand h2 { font-size: 1.5rem; line-height: 1.25; font-weight: 600; margin: 0 0 1rem; max-width: 16rem; }
.brand p { color: var(--soft); line-height: 1.6; margin: 0; max-width: 19rem; }
.ask { flex: 1 1 min(22rem, 100%); min-width: 0; }
.ask h1 { font-size: 1.5rem; line-height: 1.25; font-weight: 400; margin: 0 0 1rem; overflow-wrap: anywhere; }
.ask p { color: var(--soft); line-height: 1.6; margin: 0 0 1rem; }
.ask p.from { color: var(--ink); border-left: 2px solid var(--mark); padding-left: .75rem; overflow-wrap: anywhere; }
.address { font-family: "IBM Plex Mono", ui-monospace, Consolas, monospace; background: var(--field); padding: .75rem 1rem; margin: 0 0 1rem; overflow-wrap: anywhere; }
form { display: flex; justify-content: space-between; gap: 1rem; margin: 1.5rem 0 0; }
button, a.button { font: inherit; font-size: 1rem; font-weight: 600; padding: .625rem 1rem; cursor: pointer; text-decoration: none; }
button.primary, a.button { color: #ffffff; background: var(--blue); border: 1px solid var(--blue); }
button.primary:hover, a.button:hover { background: #0353e9; }
button.secondary { color: var(--ink); background: var(--card); border: 1px solid var(--edge); }
button.secondary:hover { background: var(--hover); }
button:focus-visible, a:focus-visible { outline: 2px solid var(--focus); outline-offset: 2px; }
footer { width: 100%; max-width: 948px; display: flex; flex-wrap: wrap; justify-content: space-between; gap: .5rem 1.25rem; padding: .75rem 0; color: var(--faint); font-size: .75rem; }
footer nav { display: flex; gap: 1.25rem; }
footer a { color: var(--faint); text-decoration: none; }
footer a:hover { color: var(--ink); }
@media (max-width: 640px) { .card { padding: 1.5rem; gap: 1.5rem; } }
</style>
</head>
<body>
<main class="card">
<div class="brand">
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 250" aria-hidden="true">
<path class="tile" stroke-linejoin="round" d="M110 120a34 34 0 0 1 6-67a46 46 0 0 1 88-8a38 38 0 0 1 8 75z"/>
<polygon class="ink" points="134,70 138,70 144,84 138,98 134,98 140,84"/>
<polygon class="ink" points="186,70 182,70 176,84 182,98 186,98 180,84"/>
<rect class="node" x="153" y="77" width="14" height="14"/>
<path d="M160 120V178M160 148H60V178M160 148H260V178"/>
<rect class="node" x="156" y="144" width="8" height="8"/>
<rect class="node" x="56" y="160" width="8" height="8"/>
<rect class="node" x="256" y="160" width="8" height="8"/>
<rect class="tile" x="30" y="178" width="60" height="48"/>
<ellipse cx="60" cy="192" rx="12" ry="4"/>
<path d="M48 192v20c0 2.2 5.4 4 12 4s12-1.8 12-4v-20M48 202c0 2.2 5.4 4 12 4s12-1.8 12-4"/>
<rect class="tile" x="130" y="178" width="60" height="48"/>
<rect x="145" y="190" width="30" height="24"/>
<path d="M145 197h30"/>
<rect class="node" x="150" y="202" width="8" height="6"/>
<rect class="tile" x="230" y="178" width="60" height="48"/>
<path stroke-linejoin="round" d="M254 190h-3a3 3 0 0 0-3 3v6l-3 3l3 3v6a3 3 0 0 0 3 3h3M266 190h3a3 3 0 0 1 3 3v6l3 3l-3 3v6a3 3 0 0 1-3 3h-3"/>
</svg>
<h2>{{.Brand}}</h2>
<p>{{.BrandText}}</p>
</div>
<div class="ask">
<h1>{{.Heading}}</h1>
{{range .Text}}<p>{{.}}</p>
{{end}}{{if .From}}<p class="from">{{.From}}</p>
{{end}}{{if .Address}}<div class="address">{{.Address}}</div>
{{end}}{{if .After}}<p>{{.After}}</p>
{{end}}{{if .Request}}<form method="post" action="{{.Action}}">
<input type="hidden" name="request" value="{{.Request}}">
<button class="secondary" type="submit" name="decision" value="cancel">{{.Cancel}}</button>
<button class="primary" type="submit" name="decision" value="continue">{{.Continue}}</button>
</form>
{{end}}{{if .Link}}<p><a class="button" href="{{.Link}}">{{.LinkText}}</a></p>
{{end}}</div>
</main>
<footer>
<span>&copy; Camel eXchange LLC.</span>
<nav><a href="{{.TermsURL}}">{{.Terms}}</a><a href="{{.PrivacyURL}}">{{.Privacy}}</a></nav>
</footer>
</body>
</html>`))

type pageOf struct {
	Lang, Title, Brand, BrandText string
	Heading                       string
	Text                          []string
	From, Address, After          string
	Action, Request               string
	Cancel, Continue              string
	Link, LinkText                string
	// Theme is the class of the page: dark, light, or none to follow the system.
	Theme                string
	Terms, Privacy       string
	TermsURL, PrivacyURL string
}

// words are the texts of the pages in one language, each written for that language.
type words struct {
	lang, brand, brandText             string
	connect, connectUnnamed            string
	rights, rightsUnnamed              string
	fromComputer, fromDevice, fromSite string
	cancel, proceed                    string
	home, homeText, homeAfter, console string
	stopped                            string
	terms, privacy                     string
	errors                             map[string]string
}

var english = words{
	lang:           "en",
	brand:          "Your integrations belong to you.",
	brandText:      "Deploy, govern and observe standard Apache Camel integrations, on our clusters or on yours.",
	connect:        "Connect %s to RMIA Platform",
	connectUnnamed: "Connect an application to RMIA Platform",
	rights:         "%s will work on RMIA Platform with your account. It can read and change what you can in the console, and nothing more.",
	rightsUnnamed:  "This application will work on RMIA Platform with your account. It can read and change what you can in the console, and nothing more.",
	fromComputer:   "The request comes from an application on this computer.",
	fromDevice:     "The request comes from an application on this device.",
	fromSite:       "The request comes from %s. Continue only if you started it there.",
	cancel:         "Cancel",
	proceed:        "Continue",
	home:           "MCP server",
	homeText:       "The application of an AI agent reaches RMIA Platform through this server, with your account. Add this address to the application as an MCP server.",
	homeAfter:      "The application then sends you here to sign in.",
	console:        "Open the console",
	stopped:        "The connection could not be made",
	terms:          "Terms of Service",
	privacy:        "Privacy Policy",
}

var french = words{
	lang:           "fr",
	brand:          "Vos intégrations vous appartiennent.",
	brandText:      "Déployez, gouvernez et observez des intégrations Apache Camel standard, sur nos clusters ou sur les vôtres.",
	connect:        "Connecter %s à RMIA Platform",
	connectUnnamed: "Connecter une application à RMIA Platform",
	rights:         "%s agira sur RMIA Platform avec votre compte. Elle pourra consulter et modifier ce que vous pouvez dans la console, rien de plus.",
	rightsUnnamed:  "Cette application agira sur RMIA Platform avec votre compte. Elle pourra consulter et modifier ce que vous pouvez dans la console, rien de plus.",
	fromComputer:   "La demande vient d'une application installée sur cet ordinateur.",
	fromDevice:     "La demande vient d'une application installée sur cet appareil.",
	fromSite:       "La demande vient de %s. Ne continuez que si vous l'avez lancée depuis ce site.",
	cancel:         "Annuler",
	proceed:        "Continuer",
	home:           "Serveur MCP",
	homeText:       "L'application d'un agent IA accède à RMIA Platform par ce serveur, avec votre compte. Ajoutez cette adresse à l'application comme serveur MCP.",
	homeAfter:      "L'application vous envoie ensuite ici pour vous connecter.",
	console:        "Ouvrir la console",
	stopped:        "La connexion n'a pas pu se faire",
	terms:          "Conditions d'utilisation",
	privacy:        "Confidentialité",
	errors: map[string]string{
		errNotRegistered:  "Cette application n'est pas enregistrée auprès de ce serveur. Relancez la connexion depuis l'application.",
		errReturnAddress:  "L'adresse de retour n'est pas l'une de celles que l'application a enregistrées.",
		errExpired:        "Cette demande de connexion n'est plus valable. Relancez-la depuis l'application.",
		errOtherBrowser:   "Cette demande de connexion n'a pas été ouverte dans ce navigateur. Relancez-la depuis l'application.",
		errSignInService:  "Le service de connexion ne répond pas. Réessayez dans un instant.",
		errCouldNotStart:  "La connexion n'a pas pu démarrer. Réessayez dans un instant.",
		errUnreadableBack: "L'adresse de retour de l'application est illisible.",
	},
}

// The messages of the pages, in English: they are the keys of the other languages.
const (
	errNotRegistered  = "This application is not registered with this server. Start again from the application."
	errReturnAddress  = "The return address is not one this application registered."
	errExpired        = "This sign-in is no longer valid. Start again from the application."
	errOtherBrowser   = "This sign-in was not opened in this browser. Start again from the application."
	errSignInService  = "The sign-in service does not answer. Try again in a moment."
	errCouldNotStart  = "The sign-in could not start. Try again in a moment."
	errUnreadableBack = "The return address of the application cannot be read."
)

// wordsFor gives the texts in the first language of the browser the pages are written in.
func wordsFor(r *http.Request) words {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		switch primary, _, _ := strings.Cut(strings.ToLower(tag), "-"); primary {
		case "fr":
			return french
		case "en":
			return english
		}
	}
	return english
}

// The theme cookie the sign-in pages and the console share, and the legal pages they link to.
const (
	themeCookie = "CAMELX_THEME"
	termsURL    = "https://legal.rmia.io/terms-of-service"
	privacyURL  = "https://legal.rmia.io/privacy-policy"
)

// themeOf gives the theme the user chose on the sign-in pages or in the console; without a
// choice the page follows the system.
func themeOf(r *http.Request) string {
	if cookie, err := r.Cookie(themeCookie); err == nil && (cookie.Value == "dark" || cookie.Value == "light") {
		return cookie.Value
	}
	return ""
}

func (t words) shell(r *http.Request, title string) pageOf {
	return pageOf{
		Lang: t.lang, Title: title + " | RMIA Platform", Brand: t.brand, BrandText: t.brandText, Heading: title,
		Theme: themeOf(r), Terms: t.terms, Privacy: t.privacy, TermsURL: termsURL, PrivacyURL: privacyURL,
	}
}

// origin says where a request comes from, in words a person reads: an application of their
// machine for an address of the machine or a scheme of an application, the site otherwise.
func (t words) origin(redirect string) string {
	back, err := url.Parse(redirect)
	if err != nil {
		return ""
	}
	switch {
	case back.Scheme != "http" && back.Scheme != "https":
		return t.fromDevice
	case loopback(back.Hostname()):
		return t.fromComputer
	}
	return strings.Replace(t.fromSite, "%s", back.Hostname(), 1)
}

func show(w http.ResponseWriter, status int, p pageOf, formTo string) {
	policy := "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'"
	if formTo != "" {
		policy += "; form-action " + formTo
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Vary", "Accept-Language, Cookie")
	w.WriteHeader(status)
	_ = page.Execute(w, p)
}

// stop shows a person why a sign-in does not go on.
func stop(w http.ResponseWriter, r *http.Request, status int, message string) {
	t := wordsFor(r)
	p := t.shell(r, t.stopped)
	if translated, ok := t.errors[message]; ok {
		message = translated
	}
	p.Text = []string{message}
	show(w, status, p, "")
}

func home(endpoint, platform string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t := wordsFor(r)
		p := t.shell(r, t.home)
		p.Text = []string{t.homeText}
		p.Address, p.After = endpoint, t.homeAfter
		p.Link, p.LinkText = platform, t.console
		show(w, http.StatusOK, p, "")
	}
}

// The mark of the platform, as the console shows it in a browser tab.
const icon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="32" height="32" role="img" aria-label="RMIA">
  <rect width="64" height="64" fill="#0F62FE"/><polygon fill="#FFFFFF" points="12.56,14.72 18.32,14.72 26.96,32 18.32,49.28 12.56,49.28 21.2,32"/><polygon fill="#FFFFFF" points="51.44,14.72 45.68,14.72 37.04,32 45.68,49.28 51.44,49.28 42.8,32"/><rect fill="#FFFFFF" x="28.4" y="28.4" width="7.2" height="7.2"/>
</svg>
`

func showIcon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = io.WriteString(w, icon)
}
