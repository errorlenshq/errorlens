package custommetrics

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/errorlenshq/errorlens/internal/scrub"
)

func TestParseStatsd(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	ps := ParseStatsd([]byte(
		"orders.placed@none:1:2|c|#region:eu,plan:pro|T1800000000\n"+
			"checkout.latency@millisecond:120.5:80:300|d|#route:/pay\n"+
			"queue.depth:7:2:9:30:4|g\n"+
			"bad name:1|c\n"+ // invalid name
			"users:1|s\n"+ // sets unsupported
			"x:NaN|c\n"+
			"old:1|c|T1000\n"+ // too old
			"secret.metric:1|c|#api_key:abc123,ok:v\\u{2c}w"), now, scrub.New(scrub.DefaultConfig))
	if len(ps) != 4 {
		t.Fatalf("points = %+v", ps)
	}
	if p := ps[0]; p.Name != "orders.placed" || p.Unit != "none" || p.Count != 2 || p.Sum != 3 || p.Tags["region"] != "eu" || !p.Time.Equal(now) {
		t.Errorf("counter = %+v", p)
	}
	if p := ps[1]; p.Type != Distribution || p.Count != 3 || p.Min != 80 || p.Max != 300 || len(p.Values) != 3 {
		t.Errorf("distribution = %+v", p)
	}
	if p := ps[2]; p.Type != Gauge || p.Last != 7 || p.Min != 2 || p.Max != 9 || p.Sum != 30 || p.Count != 4 {
		t.Errorf("gauge = %+v", p)
	}
	if p := ps[3]; p.Tags["api_key"] != scrub.Filtered || p.Tags["ok"] != "v,w" {
		t.Errorf("tags = %+v", p.Tags)
	}
	if TagsKey(map[string]string{"b": "2", "a": "1"}) != "a=1,b=2" {
		t.Error("tags key")
	}
}

func TestBucket(t *testing.T) {
	for _, x := range []float64{0.001, 1, 12.5, 1e6, -3} {
		v := BucketValue(Bucket(x))
		if math.Abs(v-x)/math.Abs(x) > 0.05 {
			t.Errorf("bucket(%v) = %v", x, v)
		}
	}
	if Bucket(0) != 0 || BucketValue(0) != 0 {
		t.Error("zero")
	}
}

func TestSeriesLimit(t *testing.T) {
	p := uuid.New()
	var ps []Point
	for i := 0; i < maxSeriesPerHour+5; i++ {
		ps = append(ps, Point{Name: "m", Tags: map[string]string{"id": uuid.NewString()}})
	}
	ps = append(ps, ps[0]) // a known tag set is still allowed
	if got := len(Limit(p, ps)); got != maxSeriesPerHour+1 {
		t.Errorf("kept %d", got)
	}
}
