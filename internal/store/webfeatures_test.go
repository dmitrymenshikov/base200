package store

import (
	"context"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/auth"
)

func TestFeaturesAndCron(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, _ := st.CreateUser(ctx, "bob", "", hash, "user")
	_, _ = st.CreatePreset(ctx, "symfony7", "S", "", "php", "7.x", "server {}", "", true, 0)
	site, _ := st.CreateSite(ctx, "demo", "demo.local", nil, "/var/www/demo", "symfony7", "8.4", "index.php", "", nil)
	if err := st.SetSiteFeature(ctx, site.ID, "gzip", true, map[string]string{"level": "6"}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListSiteFeatures(ctx, site.ID)
	if len(list) != 1 || !list[0].Enabled || list[0].Settings["level"] != "6" {
		t.Fatalf("features = %+v", list)
	}
	job, err := st.CreateCronJob(ctx, u.ID, site.ID, "*/5 * * * *", "/usr/bin/true", true)
	if err != nil {
		t.Fatal(err)
	}
	if jobs, _ := st.ListCronJobs(ctx, u.ID); len(jobs) != 1 {
		t.Fatalf("cron = %+v", jobs)
	}
	if err := st.UpdateCronJob(ctx, job.ID, site.ID, "*/5 * * * *", "/usr/bin/true", false); err != nil {
		t.Fatal(err)
	}
	job, _ = st.GetCronJob(ctx, job.ID)
	if job.Enabled {
		t.Fatal("cron still enabled")
	}
	if err := st.DeleteCronJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSite(ctx, site.ID); err != nil {
		t.Fatal(err)
	}
}
