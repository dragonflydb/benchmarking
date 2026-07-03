package pricing

import "testing"

func TestPerHour_KnownAgree(t *testing.T) {
	cases := []string{
		"c5.2xlarge",
		"C5.2XLARGE",
		"C6i.2xLarge",
		"c7g.4xlarge",
		"T4G.LARGE",
	}
	for _, in := range cases {
		in := in
		t.Run(in, func(t *testing.T) {
			known := Known(in)
			price, ok := PerHour(in, "us-east-1")
			if known != ok {
				t.Fatalf("Known=%v but PerHour ok=%v for %q", known, ok, in)
			}
			if known && price <= 0 {
				t.Fatalf("Known=true but price=%.4f for %q (would show $0.00 in approval screen)", price, in)
			}
		})
	}
}

func TestPerHour_Unknown(t *testing.T) {
	if _, ok := PerHour("not-a-real-type.9000xlarge", "us-east-1"); ok {
		t.Fatal("PerHour should return ok=false for unknown instance type")
	}
	if Known("not-a-real-type.9000xlarge") {
		t.Fatal("Known should return false for unknown instance type")
	}
}
