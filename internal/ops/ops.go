// Package ops answers "what went wrong around this time?" from the structured logs and metrics.
package ops

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

type Line map[string]any

func (l Line) str(k string) string {
	if v, ok := l[k]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

func (l Line) at() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, l.str("time"))
	return t
}

type Ops struct {
	LogDir  string
	PromURL string
	Zone    *time.Location
}

func (o *Ops) scan(keep func(Line) bool) ([]Line, error) {
	files, err := filepath.Glob(filepath.Join(o.LogDir, "*.log"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no log files in %s", o.LogDir)
	}
	var out []Line
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			var l Line
			if json.Unmarshal(sc.Bytes(), &l) == nil && keep(l) {
				out = append(out, l)
			}
		}
		fh.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at().Before(out[j].at()) })
	return out, nil
}

// ParseTime accepts RFC3339 or a clock time like "20:03", meaning the most recent one.
func (o *Ops) ParseTime(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return now, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	c, err := time.ParseInLocation("15:04", s, o.Zone)
	if err != nil {
		return time.Time{}, fmt.Errorf("time must be HH:MM or RFC3339")
	}
	n := now.In(o.Zone)
	t := time.Date(n.Year(), n.Month(), n.Day(), c.Hour(), c.Minute(), 0, 0, o.Zone)
	if t.After(n) {
		t = t.AddDate(0, 0, -1)
	}
	return t, nil
}

type group struct {
	Service, Message, Error string
	Count                   int
	First, Last             time.Time
	Examples                []string
}

// Explain groups warnings and errors in a window and compares them with the window before it.
func (o *Ops) Explain(at time.Time, window time.Duration) (string, error) {
	from, to := at.Add(-window), at.Add(window)
	lines, err := o.scan(func(l Line) bool {
		t := l.at()
		return (l.str("level") == "ERROR" || l.str("level") == "WARN") && t.After(from.Add(-2*window)) && t.Before(to)
	})
	if err != nil {
		return "", err
	}
	groups := map[string]*group{}
	before := 0
	for _, l := range lines {
		if l.at().Before(from) {
			before++
			continue
		}
		key := l.str("service") + "|" + l.str("msg") + "|" + l.str("error") + "|" + l.str("status")
		g := groups[key]
		if g == nil {
			g = &group{Service: l.str("service"), Message: l.str("msg"), Error: l.str("error"), First: l.at()}
			if s := l.str("status"); s != "" {
				g.Message += " (" + l.str("method") + " " + l.str("path") + " -> " + s + ")"
			}
			groups[key] = g
		}
		g.Count++
		g.Last = l.at()
		if id := l.str("request_id"); id != "" && len(g.Examples) < 3 {
			g.Examples = append(g.Examples, id)
		}
	}
	list := make([]*group, 0, len(groups))
	for _, g := range groups {
		list = append(list, g)
	}
	// Root causes carry an error string; rank those first, then by when they started.
	sort.Slice(list, func(i, j int) bool {
		if (list[i].Error != "") != (list[j].Error != "") {
			return list[i].Error != ""
		}
		return list[i].First.Before(list[j].First)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Window %s to %s: %d warnings/errors (%d in the preceding %s).\n",
		from.In(o.Zone).Format("15:04:05"), to.In(o.Zone).Format("15:04:05"), len(lines)-before, before, 2*window)
	for i, g := range list {
		if i == 15 {
			break
		}
		fmt.Fprintf(&b, "\n%d. [%s] %s x%d, %s to %s", i+1, g.Service, g.Message, g.Count,
			g.First.In(o.Zone).Format("15:04:05"), g.Last.In(o.Zone).Format("15:04:05"))
		if g.Error != "" {
			fmt.Fprintf(&b, "\n   cause: %s", g.Error)
		}
		if len(g.Examples) > 0 {
			fmt.Fprintf(&b, "\n   trace: %s", strings.Join(g.Examples, ", "))
		}
	}
	if len(list) == 0 {
		b.WriteString("\nNo warnings or errors were logged in this window.")
	}
	for title, q := range map[string]string{
		"5xx per second by route": `sum by (service,route) (rate(http_request_duration_seconds_count{status=~"5.."}[1m])) > 0`,
		"p95 seconds by service":  `histogram_quantile(0.95, sum by (service,le) (rate(http_request_duration_seconds_bucket[1m])))`,
	} {
		if v, err := o.Query(q, at); err == nil {
			fmt.Fprintf(&b, "\n\n%s at that time:\n%s", title, v)
		}
	}
	return b.String(), nil
}

// Trace returns every log line for one correlation ID across services.
func (o *Ops) Trace(id string) (string, error) {
	if id == "" {
		return "", fmt.Errorf("request_id is required")
	}
	lines, err := o.scan(func(l Line) bool { return l.str("request_id") == id })
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b.Write(j)
		b.WriteByte('\n')
	}
	if b.Len() == 0 {
		return "no log lines for " + id, nil
	}
	return b.String(), nil
}

// Query runs an instant PromQL query.
func (o *Ops) Query(promql string, at time.Time) (string, error) {
	if o.PromURL == "" {
		return "", fmt.Errorf("PROM_URL is not set")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(o.PromURL + "/api/v1/query?" + url.Values{"query": {promql}, "time": {at.UTC().Format(time.RFC3339)}}.Encode())
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Data struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  []any             `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range out.Data.Result {
		if len(r.Value) == 2 {
			fmt.Fprintf(&b, "  %v = %v\n", r.Metric, r.Value[1])
		}
	}
	if b.Len() == 0 {
		return "  (no data)", nil
	}
	return b.String(), nil
}
