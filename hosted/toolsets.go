package hosted

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cml-x/rmia-cli/internal/mcpserver"
)

const (
	toolsetsParameter  = "toolsets"
	readOnlyParameter  = "readonly"
	discoveryParameter = "discovery"
	// ToolsetsHeader says the same as the parameter toolsets, for a client that does not keep the
	// parameters of an address. The parameter wins over it.
	ToolsetsHeader = "X-Rmia-Toolsets"
	// These carry the other parameters to selectionOf; one sent by a client is dropped.
	readOnlyHeader  = "X-Rmia-Readonly"
	discoveryHeader = "X-Rmia-Discovery"

	invalidRequest = -32600
)

// selecting reads which tools a request asks to be shown. The MCP server sees the headers of a
// request and not its address, so the selection goes on in them. A value that is not known is
// refused, before the sign-in, with those that are.
func selecting(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		asked := strings.Join(r.Header.Values(ToolsetsHeader), ",")
		if query.Has(toolsetsParameter) {
			asked = strings.Join(query[toolsetsParameter], ",")
		}
		if _, err := mcpserver.ParseToolsets(asked); err != nil {
			refuseSelection(w, err.Error())
			return
		}
		r = r.Clone(r.Context())
		for parameter, header := range map[string]string{readOnlyParameter: readOnlyHeader, discoveryParameter: discoveryHeader} {
			on := false
			if given := query.Get(parameter); given != "" {
				var err error
				if on, err = strconv.ParseBool(given); err != nil {
					refuseSelection(w, parameter+" is true or false, not "+strconv.Quote(given))
					return
				}
			}
			r.Header.Set(header, strconv.FormatBool(on))
		}
		r.Header.Set(ToolsetsHeader, asked)
		next.ServeHTTP(w, r)
	})
}

func refuseSelection(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"jsonrpc": "2.0", "id": nil,
		"error": map[string]any{"code": invalidRequest, "message": message},
	})
}

func selectionOf(req mcp.Request) mcpserver.Selection {
	extra := req.GetExtra()
	if extra == nil {
		return mcpserver.Selection{}
	}
	sets, _ := mcpserver.ParseToolsets(extra.Header.Get(ToolsetsHeader))
	return mcpserver.Selection{Toolsets: sets, ReadOnly: extra.Header.Get(readOnlyHeader) == "true", Discovery: extra.Header.Get(discoveryHeader) == "true"}
}
