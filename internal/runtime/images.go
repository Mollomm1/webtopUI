package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"webtopui/internal/docker"
)

// Progress is aggregated pull progress across layers.
type Progress struct {
	CurrentBytes int64
	TotalBytes   int64
	Status       string
}

// Pull pulls ref and returns the digest to pin. fn is called at most once per
// interval with aggregated progress.
func (d *Driver) Pull(ctx context.Context, ref string, interval time.Duration, fn func(Progress)) (string, error) {
	type layer struct{ cur, total int64 }
	var mu sync.Mutex
	layers := map[string]*layer{}
	var last time.Time
	status := "Pulling"
	emit := func(force bool) {
		if fn == nil || (!force && time.Since(last) < interval) {
			return
		}
		last = time.Now()
		var p Progress
		for _, l := range layers {
			p.CurrentBytes += l.cur
			p.TotalBytes += l.total
		}
		p.Status = status
		fn(p)
	}
	err := d.dc.ImagePull(ctx, ref, func(ev docker.PullEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.ID != "" && !strings.Contains(ev.Status, "Pulling from") {
			l := layers[ev.ID]
			if l == nil {
				l = &layer{}
				layers[ev.ID] = l
			}
			switch {
			case ev.Status == "Downloading" && ev.ProgressDetail.Total > 0:
				l.total = ev.ProgressDetail.Total
				l.cur = ev.ProgressDetail.Current
			case ev.Status == "Download complete", ev.Status == "Pull complete", ev.Status == "Already exists",
				strings.HasPrefix(ev.Status, "Extracting"), strings.HasPrefix(ev.Status, "Verifying"):
				l.cur = l.total
			}
			if strings.HasPrefix(ev.Status, "Extracting") {
				status = "Extracting"
			} else if ev.Status == "Downloading" {
				status = "Downloading"
			}
		} else if ev.Status != "" {
			status = ev.Status
		}
		emit(false)
	})
	if err != nil {
		return "", err
	}
	mu.Lock()
	status = "Complete"
	emit(true)
	mu.Unlock()
	return d.LocalDigest(ctx, ref)
}

// LocalDigest returns the registry manifest digest of a local image (from
// RepoDigests), or its image ID when it has none (locally built).
func (d *Driver) LocalDigest(ctx context.Context, ref string) (string, error) {
	img, err := d.dc.ImageInspect(ctx, ref)
	if err != nil {
		return "", err
	}
	repo, _ := docker.SplitRef(ref)
	want := normalizeRepo(repo)
	for _, rd := range img.RepoDigests {
		r, dg := docker.SplitRef(rd)
		if normalizeRepo(r) == want {
			return dg, nil
		}
	}
	if len(img.RepoDigests) == 1 {
		_, dg := docker.SplitRef(img.RepoDigests[0])
		return dg, nil
	}
	return img.ID, nil
}

// normalizeRepo makes "postgres", "library/postgres" and "docker.io/library/postgres" equal.
func normalizeRepo(r string) string {
	r = strings.TrimPrefix(r, "docker.io/")
	r = strings.TrimPrefix(r, "index.docker.io/")
	r = strings.TrimPrefix(r, "library/")
	return r
}

// PinnedRef returns the reference that runs exactly the pinned image: repo@digest
// for registry images, or the image ID for local images.
func (d *Driver) PinnedRef(ctx context.Context, image, digest string) (string, error) {
	if digest == "" {
		return "", fmt.Errorf("image %s is not installed", image)
	}
	repo, _ := docker.SplitRef(image)
	byDigest := repo + "@" + digest
	if _, err := d.dc.ImageInspect(ctx, byDigest); err == nil {
		return byDigest, nil
	}
	if _, err := d.dc.ImageInspect(ctx, digest); err == nil {
		return digest, nil
	}
	return "", fmt.Errorf("pinned image %s is missing on this host; pull it again", byDigest)
}

// RemoteDigest asks the registry (through the daemon) for the tag's current digest.
func (d *Driver) RemoteDigest(ctx context.Context, image string) (string, error) {
	return d.dc.DistributionDigest(ctx, image)
}
