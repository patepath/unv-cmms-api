package main

import (
	"encoding/json"
	"testing"
)

func TestGeneratorBatteryUnitsScan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input any
		want  GeneratorBatteryUnits
	}{
		{"decimal bytes", []byte("2.00"), 2},
		{"zero", []byte("0.00"), 0},
		{"integer driver value", int64(3), 3},
		{"float driver value", float64(4), 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var units GeneratorBatteryUnits
			if err := units.Scan(tc.input); err != nil {
				t.Fatal(err)
			}
			if units != tc.want {
				t.Fatalf("got %d, want %d", units, tc.want)
			}
		})
	}
	for _, input := range []any{[]byte("1.50"), "bad", nil} {
		var units GeneratorBatteryUnits
		if err := units.Scan(input); err == nil {
			t.Errorf("Scan(%v) should fail", input)
		}
	}
}

func TestGeneratorBatteryUnitsJSON(t *testing.T) {
	var spec SpecGenerator
	if err := json.Unmarshal([]byte(`{"battery_units":0}`), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.BatteryUnits == nil || *spec.BatteryUnits != 0 {
		t.Fatalf("zero count was not preserved: %+v", spec.BatteryUnits)
	}
	if err := json.Unmarshal([]byte(`{"battery_units":1.5}`), &spec); err == nil {
		t.Fatal("fractional battery count should be rejected")
	}
}
