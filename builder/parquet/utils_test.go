package parquet

import (
	"testing"
)

func Test_convertUUID(t *testing.T) {
	bytes := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0xfe, 0xdc, 0xba, 0x98, 0x76, 0x54, 0x32, 0x10}
	uuid := convertUUID(bytes)
	if uuid != "01234567-89ab-cdef-fedc-ba9876543210" {
		t.Errorf("ConvertUUID(%v) = %v; want %v", bytes, uuid, "01234567-89ab-cdef-fedc-ba9876543210")
	}
}

func TestDuckDBStringLiteral(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "", want: "''"},
		{input: "plain", want: "'plain'"},
		{input: "it's", want: "'it''s'"},
		{input: "a'; DROP TABLE data; --", want: "'a''; DROP TABLE data; --'"},
	}
	for _, testCase := range tests {
		if got := duckDBStringLiteral(testCase.input); got != testCase.want {
			t.Errorf("duckDBStringLiteral(%q) = %q; want %q", testCase.input, got, testCase.want)
		}
	}
}

func TestDuckDBStringList(t *testing.T) {
	if got := duckDBStringList([]string{"a"}); got != "'a'" {
		t.Errorf("single value = %q; want %q", got, "'a'")
	}
	if got := duckDBStringList([]string{"a", "b'c"}); got != "['a','b''c']" {
		t.Errorf("multiple values = %q; want %q", got, "['a','b''c']")
	}
}
