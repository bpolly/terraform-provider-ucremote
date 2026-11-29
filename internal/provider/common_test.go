package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
)

func TestJSONObjectValidator(t *testing.T) {
	for in, wantErr := range map[string]bool{`{"a":1}`: false, `{}`: false, `null`: true, `[1]`: true, `"x"`: true} {
		resp := &validator.StringResponse{}
		jsonObject{}.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("params"), ConfigValue: types.StringValue(in)}, resp)
		if got := resp.Diagnostics.HasError(); got != wantErr {
			t.Errorf("%s: error=%v, want %v", in, got, wantErr)
		}
	}
}

func TestPreserveItemFlags(t *testing.T) {
	f, tr := false, true
	live := []client.Item{
		{Type: "select", Select: &client.ItemSelect{SelectID: "s1", ShowName: &f}},
		{Type: "sensor", Sensor: &client.ItemSensor{SensorID: "t1", ShowLabel: &f, ShowUnit: &tr}},
	}
	items := []client.Item{
		{Type: "sensor", Sensor: &client.ItemSensor{SensorID: "t1"}},
		{Type: "select", Select: &client.ItemSelect{SelectID: "s1"}},
		{Type: "select", Select: &client.ItemSelect{SelectID: "new"}},
	}
	preserveItemFlags(live, items)
	if s := items[0].Sensor; s.ShowLabel == nil || *s.ShowLabel || s.ShowUnit == nil || !*s.ShowUnit {
		t.Errorf("sensor flags not preserved: %+v", s)
	}
	if s := items[1].Select; s.ShowName == nil || *s.ShowName {
		t.Errorf("select flag not preserved: %+v", s)
	}
	if items[2].Select.ShowName != nil {
		t.Error("new item should get no flag")
	}
}
