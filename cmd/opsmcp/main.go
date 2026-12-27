// opsmcp is an MCP server (JSON-RPC over stdio) so an AI assistant can investigate incidents.
// It also works directly: opsmcp ask 20:03
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/mehtadhruv2104/blinkit-festive-sale/internal/ops"
	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

type obj = map[string]any

func tool(name, desc string, props obj, required ...string) obj {
	return obj{"name": name, "description": desc,
		"inputSchema": obj{"type": "object", "properties": props, "required": append([]string{}, required...)}}
}

var str = obj{"type": "string"}

var tools = []obj{
	tool("explain_errors", "Why did errors spike at a time? Groups warnings and errors across services, with causes, example request IDs and metrics.",
		obj{"time": obj{"type": "string", "description": "HH:MM or RFC3339; empty means now"}, "window_minutes": obj{"type": "integer"}}),
	tool("trace_request", "All log lines for one correlation ID across services.", obj{"request_id": str}, "request_id"),
	tool("query_metrics", "Run an instant PromQL query.", obj{"query": str, "time": str}, "query"),
}

func call(o *ops.Ops, name string, a struct {
	Time      string `json:"time"`
	Window    int    `json:"window_minutes"`
	RequestID string `json:"request_id"`
	Query     string `json:"query"`
}) (string, error) {
	at, err := o.ParseTime(a.Time, time.Now())
	if err != nil {
		return "", err
	}
	switch name {
	case "explain_errors":
		if a.Window <= 0 || a.Window > 120 {
			a.Window = 2
		}
		return o.Explain(at, time.Duration(a.Window)*time.Minute)
	case "trace_request":
		return o.Trace(a.RequestID)
	case "query_metrics":
		return o.Query(a.Query, at)
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func main() {
	zone, err := time.LoadLocation(p.Env("OPS_TZ", "Asia/Kolkata"))
	if err != nil {
		zone = time.UTC
	}
	o := &ops.Ops{LogDir: p.Env("LOG_DIR", "logs"), PromURL: os.Getenv("PROM_URL"), Zone: zone}

	if len(os.Args) > 1 && os.Args[1] == "ask" {
		at, err := o.ParseTime(append(os.Args, "")[2], time.Now())
		var out string
		if err == nil {
			out, err = o.Explain(at, 2*time.Minute)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64*1024), 1<<20)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Version   string          `json:"protocolVersion"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue // notifications need no reply
		}
		res := obj{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			v := req.Params.Version
			if v == "" {
				v = "2025-06-18"
			}
			res["result"] = obj{"protocolVersion": v, "capabilities": obj{"tools": obj{}},
				"serverInfo": obj{"name": "flashsale-ops", "version": "1.0"}}
		case "ping":
			res["result"] = obj{}
		case "tools/list":
			res["result"] = obj{"tools": tools}
		case "tools/call":
			var a struct {
				Time      string `json:"time"`
				Window    int    `json:"window_minutes"`
				RequestID string `json:"request_id"`
				Query     string `json:"query"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &a)
			text, err := call(o, req.Params.Name, a)
			if err != nil {
				text = err.Error()
			}
			res["result"] = obj{"content": []obj{{"type": "text", "text": text}}, "isError": err != nil}
		default:
			res["error"] = obj{"code": -32601, "message": "method not found"}
		}
		_ = out.Encode(res)
	}
}
