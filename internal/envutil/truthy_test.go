package envutil

import "testing"

func TestParseOptionalBool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in      string
		wantV   bool
		wantSet bool
		wantErr string
	}{
		{in: "1", wantV: true, wantSet: true},
		{in: "TRUE", wantV: true, wantSet: true},
		{in: "yes", wantV: true, wantSet: true},
		{in: " On ", wantV: true, wantSet: true},
		{in: "0", wantSet: true},
		{in: "False", wantSet: true},
		{in: "no", wantSet: true},
		{in: "off", wantSet: true},
		{in: ""},
		{in: "   "},
		{in: "ture", wantErr: `invalid boolean "ture" (use 1, true, yes, on or 0, false, no, off)`},
		{in: "2", wantErr: `invalid boolean "2" (use 1, true, yes, on or 0, false, no, off)`},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			v, set, err := ParseOptionalBool(tt.in)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("ParseOptionalBool(%q) error = %v, want %q", tt.in, err, tt.wantErr)
				}
				return
			}
			if err != nil || v != tt.wantV || set != tt.wantSet {
				t.Fatalf("ParseOptionalBool(%q) = %v, %v, %v; want %v, %v, nil", tt.in, v, set, err, tt.wantV, tt.wantSet)
			}
		})
	}
}
