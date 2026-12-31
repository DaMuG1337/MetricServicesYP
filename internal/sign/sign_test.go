package sign

import (
	"strings"
	"testing"
)

func TestComputeKnownVectors(t *testing.T) {
	tests := []struct {
		name string
		data string
		key  string
		want string
	}{
		{
			name: "RFC 4231 test case 2",
			data: "what do ya want for nothing?",
			key:  "Jefe",
			want: "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
		},
		{
			name: "empty body",
			data: "",
			key:  "secret",
			want: "f9e66e179b6747ae54108f82f8ade8b3c25d76fd30afde6c395822c530196169",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Compute([]byte(tt.data), []byte(tt.key))
			if got != tt.want {
				t.Fatalf("Compute() = %s, want %s", got, tt.want)
			}
			if !Verify([]byte(tt.data), []byte(tt.key), got) {
				t.Fatal("Verify() rejected valid signature")
			}
		})
	}
}

func TestVerify(t *testing.T) {
	data := []byte(`[{"id":"Alloc","type":"gauge","value":123}]`)
	key := []byte("secret")
	valid := Compute(data, key)

	t.Run("uppercase hex is valid", func(t *testing.T) {
		if !Verify(data, key, strings.ToUpper(valid)) {
			t.Fatal("Verify() must accept uppercase hex of correct MAC")
		}
	})

	rejected := []struct {
		name string
		data []byte
		key  []byte
		sig  string
	}{
		{"empty signature", data, key, ""},
		{"not hex", data, key, "zzzz"},
		{"too short hex", data, key, "abcd"},
		{
			"all zeros",
			data,
			key,
			"0000000000000000000000000000000000000000000000000000000000000000",
		},
		{"changed body", []byte(`[{"id":"Alloc","type":"gauge","value":999}]`), key, valid},
		{"wrong key", data, []byte("wrong-key"), valid},
	}

	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			if Verify(tt.data, tt.key, tt.sig) {
				t.Fatalf("Verify(%q) = true, want false", tt.sig)
			}
		})
	}
}
