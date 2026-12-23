package config

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

// group holds variables of its own, under its field's name.
type group struct {
	Image string `envconfig:"IMAGE"`
}

// settings has a field of each kind that Read reads.
type settings struct {
	URLs
	Group    group
	Address  string        `envconfig:"ADDRESS" default:":8080"`
	Emails   []string      `envconfig:"EMAILS"`
	Seed     bool          `envconfig:"SEED"`
	Count    int           `envconfig:"COUNT"`
	Cap      *int64        `envconfig:"CAP"`
	Open     *bool         `envconfig:"OPEN"`
	Interval time.Duration `envconfig:"INTERVAL" default:"5s"`
	Level    slog.Level    `envconfig:"LEVEL"`
	MaxSize  Size          `envconfig:"MAX_SIZE" default:"1Ki"`
}

func TestRead(t *testing.T) {
	open, limit := false, int64(7)
	tests := []struct {
		name string
		env  map[string]string
		want settings
	}{
		{name: "nothing set", want: settings{Address: ":8080", Interval: 5 * time.Second, MaxSize: 1 << 10}},
		{
			name: "every variable",
			env: map[string]string{"COBRANCH_REST_URL": "https://api.example.com", "COBRANCH_GROUP_IMAGE": "agent:1", "COBRANCH_ADDRESS": ":9090",
				"COBRANCH_EMAILS": "a@example.com,b@example.com", "COBRANCH_SEED": "true", "COBRANCH_COUNT": "3", "COBRANCH_CAP": "7", "COBRANCH_OPEN": "false",
				"COBRANCH_INTERVAL": "1m", "COBRANCH_LEVEL": "warn", "COBRANCH_MAX_SIZE": "2Ki"},
			want: settings{URLs: URLs{REST: mustURL(t, "https://api.example.com")}, Group: group{Image: "agent:1"}, Address: ":9090",
				Emails: []string{"a@example.com", "b@example.com"}, Seed: true, Count: 3, Cap: &limit, Open: &open, Interval: time.Minute, Level: slog.LevelWarn,
				MaxSize: 2 << 10},
		},
		{name: "set empty, which no default replaces", env: map[string]string{"COBRANCH_ADDRESS": "", "COBRANCH_EMAILS": ""},
			want: settings{Emails: []string{}, Interval: 5 * time.Second, MaxSize: 1 << 10}},
		{name: "without the prefix, unless it is set with it too", env: map[string]string{"ADDRESS": ":1", "COUNT": "1", "COBRANCH_COUNT": "2"},
			want: settings{Address: ":1", Count: 2, Interval: 5 * time.Second, MaxSize: 1 << 10}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got settings
			if err := Read(variables(tt.env), &got); err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Read() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestReadRefuses(t *testing.T) {
	tests := []struct {
		name    string
		spec    any
		env     map[string]string
		wantErr string
	}{
		{name: "a required variable that isn't set", spec: &struct {
			Token string `envconfig:"TOKEN" required:"true"`
		}{}, wantErr: "required key TOKEN missing value"},
		{name: "a value of another kind", spec: &settings{}, env: map[string]string{"COBRANCH_COUNT": "many"},
			wantErr: "assigning COBRANCH_COUNT to Count: converting 'many' to type int"},
		{name: "a value its type refuses", spec: &settings{}, env: map[string]string{"COBRANCH_REST_URL": "api"}, wantErr: "assigning COBRANCH_REST_URL to REST"},
		{name: "a type it doesn't read", spec: &struct {
			Ratio float64 `envconfig:"RATIO"`
		}{}, env: map[string]string{"COBRANCH_RATIO": "0.5"}, wantErr: "config reads no float64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := Read(variables(tt.env), tt.spec); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Read() = %v, want %q in it", err, tt.wantErr)
			}
		})
	}
}
