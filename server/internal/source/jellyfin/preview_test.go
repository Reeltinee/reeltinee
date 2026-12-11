package jellyfin

import (
	"context"
	"encoding/json"
	"testing"
)

// The browse preview: a series' logo, network, season
// count and end year; an episode takes its series' logo.
func TestDetailPreviewFields(t *testing.T) {
	s, _, _ := newTest(t)
	var series itemDTO
	if err := json.Unmarshal([]byte(`{"Id":"`+series1+`","Name":"The Wire","Type":"Series",
		"ImageTags":{"Primary":"p","Logo":"lg"},"Studios":[{"Name":" "},{"Name":"HBO"},{"Name":"Other"}],
		"ChildCount":5,"Status":"Ended","EndDate":"2008-03-09T00:00:00.0000000Z","ProductionYear":2002}`), &series); err != nil {
		t.Fatal(err)
	}
	d := s.c.mapDetail(series)
	if d.Logo != s.c.base+"/Items/"+series1+"/Images/Logo?tag=lg&maxWidth=800&quality=90" ||
		d.Network != "HBO" || d.SeasonCount != 5 || d.EndYear != 2008 {
		t.Errorf("series %+v", d)
	}

	// A running series has no end year, whatever EndDate says.
	series.Status = "Continuing"
	if d := s.c.mapDetail(series); d.EndYear != 0 || d.SeasonCount != 5 {
		t.Errorf("continuing %+v", d)
	}

	var ep itemDTO
	if err := json.Unmarshal([]byte(`{"Id":"`+movie1+`","Name":"Pilot","Type":"Episode","ChildCount":3,
		"ParentLogoItemId":"`+series1+`","ParentLogoImageTag":"lg"}`), &ep); err != nil {
		t.Fatal(err)
	}
	d = s.c.mapDetail(ep)
	if d.Logo != s.c.base+"/Items/"+series1+"/Images/Logo?tag=lg&maxWidth=800&quality=90" || d.SeasonCount != 0 {
		t.Errorf("episode %+v", d)
	}
	// A parent logo whose id isn't one the server could have made is
	// dropped, as backdrops are.
	ep.ParentLogoItemID = "../x"
	if d := s.c.mapDetail(ep); d.Logo != "" {
		t.Errorf("bad parent id kept: %q", d.Logo)
	}
}

// The season count is the numbered seasons, not ChildCount, which counts
// specials too; an ended series with no end date has no end year.
func TestDetailSeasonCount(t *testing.T) {
	s, _, _ := newTest(t)
	d, err := s.Detail(context.Background(), viewer, series1)
	if err != nil {
		t.Fatal(err)
	}
	if d.SeasonCount != 1 {
		t.Errorf("season count %d, want 1", d.SeasonCount)
	}
	var series itemDTO
	if err := json.Unmarshal([]byte(`{"Id":"`+series1+`","Type":"Series","Status":"Ended","EndDate":""}`), &series); err != nil {
		t.Fatal(err)
	}
	if d := s.c.mapDetail(series); d.EndYear != 0 {
		t.Errorf("end year %d without an end date", d.EndYear)
	}
}
