package hosted

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/cml-x/rmia-cli/internal/page"
)

// The pages a person sees are drawn by internal/page, as the one of rmia login.
type pageOf = page.Page

// words are the texts of the pages in one language, each written for that language.
type words struct {
	page.Language
	connect, connectUnnamed            string
	rights, rightsUnnamed              string
	fromComputer, fromDevice, fromSite string
	cancel, proceed                    string
	home, homeText, homeAfter, console string
	stopped                            string
	errors                             map[string]string
}

var english = words{
	Language:       page.English,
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
}

var french = words{
	Language:       page.French,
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
	if page.IsFrench(r) {
		return french
	}
	return english
}

// The theme cookie and the legal pages, as internal/page names them.
const (
	themeCookie = page.ThemeCookie
	termsURL    = page.TermsURL
	privacyURL  = page.PrivacyURL
)

func (t words) shell(r *http.Request, title string) pageOf {
	return t.Language.Shell(r, title, iconPath)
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
	page.Show(w, status, p, formTo)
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

func showIcon(w http.ResponseWriter, r *http.Request) {
	page.ShowIcon(w, r)
}
