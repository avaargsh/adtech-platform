package contextdata

import "testing"

func TestValidateRejectsCorruptedImportedDataset(t *testing.T) {
	for _, tc := range []struct {
		name string
		change func(*Dataset)
	}{
		{"version", func(d *Dataset){d.Version="unknown"}},
		{"repeated seed", func(d *Dataset){d.Config.TestSeed=d.Config.TrainSeed}},
		{"split seed", func(d *Dataset){d.Splits[2].Seed=d.Splits[0].Seed}},
		{"split order", func(d *Dataset){d.Splits[0],d.Splits[1]=d.Splits[1],d.Splits[0]}},
		{"duplicate identity", func(d *Dataset){d.Splits[1].Rows[0].ID=d.Splits[0].Rows[0].ID}},
		{"unknown feature", func(d *Dataset){d.Splits[0].Rows[0].Device="unknown"}},
		{"missing conditional label", func(d *Dataset){for i:=range d.Splits[0].Rows{r:=&d.Splits[0].Rows[i];if r.Click{r.ConversionGivenClick=nil;break}}}},
		{"nonclick conditional label", func(d *Dataset){for i:=range d.Splits[0].Rows{r:=&d.Splits[0].Rows[i];if !r.Click{v:=false;r.ConversionGivenClick=&v;break}}}},
		{"impossible conversion", func(d *Dataset){r:=&d.Splits[0].Rows[0];r.Click=false;r.Conversion=true;r.ConversionGivenClick=nil}},
		{"summary drift", func(d *Dataset){d.Splits[0].Clicks++}},
		{"missing class", func(d *Dataset){s:=&d.Splits[0];s.Conversions=0;for i:=range s.Rows{r:=&s.Rows[i];r.Conversion=false;if r.Click{v:=false;r.ConversionGivenClick=&v}}}},
	} {
		t.Run(tc.name,func(t *testing.T){
			ds,err:=Generate(DefaultConfig());if err!=nil{t.Fatal(err)}
			if err:=Validate(ds);err!=nil{t.Fatal("valid dataset rejected",err)}
			tc.change(&ds)
			if err:=Validate(ds);err==nil{t.Fatal("corrupt dataset accepted")}
		})
	}
}
