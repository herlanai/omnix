package tools

import (
	"context"
	"fmt"
	"time"
)

// CurrentTimeName is the model-visible name of the built-in clock tool.
const CurrentTimeName = "get_current_time"

// CurrentTime is one clock reading. DateTime uses RFC 3339 and Weekday is
// the full English weekday in the requested time zone.
type CurrentTime struct {
	DateTime    string `json:"datetime"`
	Weekday     string `json:"weekday"`
	TimeZone    string `json:"timezone"`
	UTCOffset   string `json:"utc_offset"`
	UnixSeconds int64  `json:"unix_seconds"`
}

// NewCurrentTimeTool reads the host's local clock on each call. For a
// remote user, use NewCurrentTimeToolIn with their preferred location.
func NewCurrentTimeTool() *Tool {
	return NewCurrentTimeToolIn(time.Local)
}

// NewCurrentTimeToolIn sets the default zone for this tool only. A nil
// location uses time.Local. A call may request another IANA time zone.
func NewCurrentTimeToolIn(loc *time.Location) *Tool {
	if loc == nil {
		loc = time.Local
	}
	return currentTimeTool(loc, time.Now)
}

func currentTimeTool(defaultZone *time.Location, now func() time.Time) *Tool {
	return &Tool{
		Name:         CurrentTimeName,
		Description:  "Read the current date, time, weekday and UTC offset. Call again for each time-sensitive question, including relative dates like today or tomorrow. State the time zone used.",
		ParallelSafe: true,
		Schema: &JsonSchemaNode{
			Type: TypeObject, AdditionalProperties: new(false),
			Properties: map[string]*JsonSchemaNode{
				"timezone": {
					Type: TypeString, MinLength: new(1), MaxLength: new(128),
					Description: "Optional IANA time zone, e.g. Asia/Shanghai, America/New_York or UTC. Omit to use the application's default time zone.",
				},
			},
		},
		Execute: func(ctx context.Context, input map[string]any) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			zone := defaultZone
			if raw, provided := input["timezone"]; provided {
				name, _ := raw.(string)
				// LoadLocation treats an empty string as UTC and "Local" as
				// the process zone, which can differ from the user's default.
				if name == "" || name == "Local" {
					return nil, fmt.Errorf("use an IANA timezone or omit timezone for the configured default")
				}
				loc, err := time.LoadLocation(name)
				if err != nil {
					return nil, fmt.Errorf("unknown timezone %q, use an IANA name such as Asia/Shanghai or UTC", name)
				}
				zone = loc
			}
			t := now().In(zone)
			return CurrentTime{
				DateTime: t.Format(time.RFC3339), Weekday: t.Weekday().String(),
				TimeZone: zone.String(), UTCOffset: t.Format("-07:00"), UnixSeconds: t.Unix(),
			}, nil
		},
	}
}
