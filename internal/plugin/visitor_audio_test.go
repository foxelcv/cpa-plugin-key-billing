package plugin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"cpa-key-billing/internal/billing"
)

// Visitor responses copy fields by hand, so a new pricing field would vanish for visitors without an error.
func TestVisitorViewsCarryEveryCostAndPriceField(t *testing.T) {
	cost, price := reflect.TypeFor[visitorCost](), jsonNames(reflect.TypeFor[visitorPrice]())
	names := jsonNames(cost)
	for name := range jsonNames(reflect.TypeFor[billing.Cost]()) {
		if !names[name] {
			t.Errorf("visitor cost lacks %s", name)
		}
	}
	for name := range jsonNames(reflect.TypeFor[billing.PriceRates]()) {
		if !price[name] {
			t.Errorf("visitor price lacks %s", name)
		}
	}

	rate := func(value float64) *float64 { return &value }
	rates := billing.PriceRates{InputPer1M: 1, OutputPer1M: 2, AudioInputPer1M: rate(3), AudioCacheReadPer1M: rate(4), AudioOutputPer1M: rate(5)}
	raw, err := json.Marshal(newVisitorPrices([]billing.PriceRow{{ModelID: "audio-model", PriceRates: rates}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"audio_input_per_1m":3`, `"audio_cache_read_per_1m":4`, `"audio_output_per_1m":5`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("visitor price %s lacks %s", raw, want)
		}
	}
}

func jsonNames(structure reflect.Type) map[string]bool {
	names := map[string]bool{}
	for i := range structure.NumField() {
		name, _, _ := strings.Cut(structure.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names[name] = true
		}
	}
	return names
}
