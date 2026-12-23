package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"

	"github.com/cml-x/rmia-cli/internal/cli"
)

// observingPerMinute is how many readings of RMIA Observe a user has in a minute, on each
// instance of the server.
const observingPerMinute = 60

// quota counts the readings of each user in the minute under way.
type quota struct {
	mu     sync.Mutex
	most   int
	now    func() time.Time
	minute time.Time
	used   map[string]int
}

func newQuota(most int) *quota { return &quota{most: most, now: time.Now} }

// take counts a reading of the user; refused, it gives how long to wait.
func (q *quota) take(user string) (wait time.Duration, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	if minute := now.Truncate(time.Minute); q.used == nil || !minute.Equal(q.minute) {
		q.minute, q.used = minute, map[string]int{}
	}
	if q.used[user] >= q.most {
		return q.minute.Add(time.Minute).Sub(now), false
	}
	q.used[user]++
	return 0, true
}

// observingLimited refuses the readings of RMIA Observe a user asks beyond the quota.
func observingLimited(q *quota) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
			if method != toolsCall || !ok || params == nil || !cli.ReadsObserve(params.Name) {
				return next(ctx, method, req)
			}
			user := ""
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
				user = extra.TokenInfo.UserID
			}
			if wait, ok := q.take(user); !ok {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(
					"%d readings of logs, metrics and traces a minute at most: call again in %d seconds", q.most, int(wait.Seconds())+1)}}}, nil
			}
			return next(ctx, method, req)
		}
	}
}

// observedScope says where and when a reading of RMIA Observe looked. The other arguments, such as
// the text searched, are not reported.
func observedScope(params *mcp.CallToolParamsRaw) []attribute.KeyValue {
	if !cli.ReadsObserve(params.Name) {
		return nil
	}
	var given map[string]any
	if json.Unmarshal(params.Arguments, &given) != nil {
		return nil
	}
	var attrs []attribute.KeyValue
	for _, one := range [][2]string{
		{"business_unit", "rmia.business_unit.id"}, {"env", "rmia.environment"}, {"since", "rmia.period.since"}, {"until", "rmia.period.until"},
	} {
		if value, ok := given[one[0]].(string); ok && value != "" {
			if len(value) > maxToolName {
				value = value[:maxToolName]
			}
			attrs = append(attrs, attribute.String(one[1], value))
		}
	}
	return attrs
}
