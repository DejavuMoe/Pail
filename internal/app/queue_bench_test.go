package app

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// benchUploadSpec is the task of one file of a folder upload as the scan makes
// it, with work that does nothing: what is left is the queue's own cost.
func benchUploadSpec(s *Service, group string, i int) taskSpec {
	spec := s.uploadTaskSpec(group, uploadJob{
		Dest:  Location{AccountID: "acc", Bucket: "bucket", Prefix: "photos/2026/"},
		Local: fmt.Sprintf(`C:\Users\someone\Pictures\2026\album-%03d\IMG_%06d.jpg`, i/1000, i),
		Key:   fmt.Sprintf("photos/2026/album-%03d/IMG_%06d.jpg", i/1000, i), Policy: ConflictRename, Size: 2 << 20,
	})
	spec.Work = okWork
	return spec
}

// One iteration is one file of a folder transfer from submit to its last
// event, at the default limits and with one subscriber, as the desktop app and
// the command line have; with the log file on, until its line is in the file.
// Run it with a fixed count, for example -benchtime 10000x.
func BenchmarkQueueDrain(b *testing.B) {
	for _, name := range []string{"nolog", "logfile"} {
		b.Run(name, func(b *testing.B) {
			s := newTestService(b, nil)
			if name == "logfile" {
				st := s.Settings()
				st.LogToFile = true
				if err := s.SaveSettings(st); err != nil {
					b.Fatal(err)
				}
			}
			var events atomic.Int64
			s.Subscribe(func(Event) { events.Add(1) })
			group := s.newGroupID()
			var done sync.WaitGroup
			done.Add(b.N)
			specs := make([]taskSpec, b.N)
			for i := range specs {
				specs[i] = benchUploadSpec(s, group, i)
				specs[i].Work = func(ctx context.Context, r *run) error {
					r.SetTotal(1, 1)
					r.SetBytes(1)
					r.Item(ItemResult{Key: "k", Status: ItemSucceeded})
					done.Done()
					return nil
				}
			}
			dropped := func() int64 { return 0 }
			if k := s.lg.p.Load(); k != nil {
				dropped = k.drops.Load
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range specs {
				s.submit(specs[i])
			}
			done.Wait()
			for {
				if g, _ := s.TaskGroup(group); g.Pending == 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			lost := dropped()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			err := s.Shutdown(ctx) // writes what the log still holds
			cancel()
			b.StopTimer()
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(events.Load())/float64(b.N), "events/task")
			b.ReportMetric(float64(lost), "dropped-lines")
		})
	}
}

// Reading the queue while a folder transfer is in it: what a view pays for a
// snapshot, and what it pays for one task or one group.
func BenchmarkQueueRead(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		s := newTestService(b, nil)
		setLimits(b, s, 1, 1, 8)
		gate := make(chan struct{})
		s.submit(taskSpec{Kind: KindUpload, Title: "gate", Work: func(ctx context.Context, r *run) error {
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return nil
		}})
		group := s.newGroupID()
		var last string
		for i := 0; i < n; i++ {
			last = s.submit(benchUploadSpec(s, group, i))
		}
		b.Run(fmt.Sprintf("Tasks/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if len(s.Tasks()) != n+1 {
					b.Fatal("a task is missing")
				}
			}
		})
		b.Run(fmt.Sprintf("Task/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := s.Task(last); !ok {
					b.Fatal("the task is missing")
				}
			}
		})
		b.Run(fmt.Sprintf("GroupProgress/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if g, ok := s.GroupProgress(group); !ok || g.Files != n {
					b.Fatal("the group is wrong")
				}
			}
		})
		close(gate)
	}
}

// A log line is searched for secrets before it is written. Most lines have
// nothing that looks like one.
func BenchmarkRedact(b *testing.B) {
	for _, c := range []struct{ name, line string }{
		{"plain", `C:\Users\someone\Pictures\2026\album-004\IMG_004711.jpg → photos/2026/album-004/IMG_004711.jpg`},
		{"error", `operation error S3: PutObject, https response error StatusCode: 403, RequestID: 4442587FB7D0A2F9, api error AccessDenied: Access Denied`},
		{"secret", `GET https://user:hunter2@example.com/bucket/key?X-Amz-Signature=0123456789abcdef&X-Amz-Credential=AKIAEXAMPLE`},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(c.line)))
			for b.Loop() {
				redact(c.line)
			}
		})
	}
}
