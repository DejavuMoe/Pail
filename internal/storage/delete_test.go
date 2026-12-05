package storage

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func ids(n int) []ObjectID {
	out := make([]ObjectID, n)
	for i := range out {
		out[i] = ObjectID{Key: fmt.Sprintf("key-%03d", i/3), VersionID: fmt.Sprintf("v-%04d", i)}
	}
	return out
}

func counts(rs []DeleteResult) map[DeleteStatus]int {
	m := map[DeleteStatus]int{}
	for _, r := range rs {
		m[r.Status]++
	}
	return m
}

func FuzzDeleteAcknowledgements(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 2, 3, 4}) // one success, a conflicting pair, an unsolicited success
	f.Add([]byte{0, 0, 1, 5})
	f.Fuzz(func(t *testing.T, response []byte) {
		if len(response) > 128 {
			return
		}
		objects := [3]ObjectID{{Key: "file", VersionID: "v1"}, {Key: "file", VersionID: "v2"}, {Key: "unrequested"}}
		order := []int{0, 1, 0} // the client sends each identity once
		index := map[ObjectID][]int{}
		results := make([]DeleteResult, len(order))
		for i, which := range order {
			id := objects[which]
			index[id] = append(index[id], i)
			results[i] = DeleteResult{Key: id.Key, VersionID: id.VersionID}
		}
		out := &s3.DeleteObjectsOutput{}
		for _, b := range response {
			id := objects[(b%6)/2]
			if b%2 == 0 {
				out.Deleted = append(out.Deleted, types.DeletedObject{Key: aws.String(id.Key), VersionId: aws.String(id.VersionID)})
			} else {
				out.Errors = append(out.Errors, types.Error{Key: aws.String(id.Key), VersionId: aws.String(id.VersionID), Code: aws.String("AccessDenied")})
			}
		}
		reconcileDelete(results, index, out)
		for i, which := range order {
			successes, failures := 0, 0
			for _, b := range response {
				switch int(b % 6) {
				case 2 * which:
					successes++
				case 2*which + 1:
					failures++
				}
			}
			want := DeleteUnknown
			switch {
			case successes == 1 && failures == 0:
				want = DeleteSucceeded
			case successes == 0 && failures == 1:
				want = DeleteFailed
			}
			if got, id := results[i], objects[which]; got.Status != want || got.Key != id.Key || got.VersionID != id.VersionID {
				t.Fatalf("response %v, item %d: %+v, want %s for %+v", response, i, got, want, id)
			}
		}
	})
}

func assertCounts(t *testing.T, rs []DeleteResult, ok, failed, unknown, unprocessed int) {
	t.Helper()
	m := counts(rs)
	if m[DeleteSucceeded] != ok || m[DeleteFailed] != failed || m[DeleteUnknown] != unknown || m[DeleteUnprocessed] != unprocessed {
		t.Fatalf("counts=%v want %d/%d/%d/%d", m, ok, failed, unknown, unprocessed)
	}
}

type xmlItem struct {
	Key       string `xml:"Key"`
	VersionID string `xml:"VersionId"`
	Code      string `xml:"Code,omitempty"`
	Message   string `xml:"Message,omitempty"`
}

func TestDeleteObjectsProtocolChunksAndOrder(t *testing.T) {
	t.Parallel()
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			sel := ids(1005)
			// Each batch is placed by the index in its first version ID
			// (v-NNNN), not by how many objects came before it: the SDK may
			// resend a batch whose answer did not reach it, and that repeat
			// must neither shift the next batch nor count as another one.
			var mu sync.Mutex
			batches := map[int]int{} // first index -> objects
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/bucket" || !r.URL.Query().Has("delete") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(400)
					return
				}
				var body struct {
					Objects []xmlItem `xml:"Object"`
					Quiet   *bool     `xml:"Quiet"`
				}
				if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var offset int
				if len(body.Objects) == 0 {
					t.Error("empty batch")
					w.WriteHeader(400)
					return
				}
				if _, err := fmt.Sscanf(body.Objects[0].VersionID, "v-%d", &offset); err != nil ||
					offset < 0 || offset%1000 != 0 || offset+len(body.Objects) > len(sel) {
					t.Errorf("batch starts at %q with %d objects", body.Objects[0].VersionID, len(body.Objects))
					w.WriteHeader(400)
					return
				}
				if want := min(1000, len(sel)-offset); len(body.Objects) != want || body.Quiet == nil || *body.Quiet {
					t.Errorf("batch at %d: objects=%d quiet=%v want=%d", offset, len(body.Objects), aws.ToBool(body.Quiet), want)
				}
				var resp struct {
					XMLName xml.Name  `xml:"DeleteResult"`
					Deleted []xmlItem `xml:"Deleted"`
					Errors  []xmlItem `xml:"Error"`
				}
				for i := len(body.Objects) - 1; i >= 0; i-- { // acknowledgements in reverse order
					v := body.Objects[i]
					if v.Key != sel[offset+i].Key || v.VersionID != sel[offset+i].VersionID {
						t.Errorf("selection changed at %d: %+v", offset+i, v)
					}
					if partial && (offset+i == 7 || offset+i == 998 || offset+i == 1002) {
						v.Code, v.Message = "AccessDenied", fmt.Sprintf("failure-%d", offset+i)
						resp.Errors = append(resp.Errors, v)
					} else {
						resp.Deleted = append(resp.Deleted, v)
					}
				}
				mu.Lock()
				batches[offset] = len(body.Objects)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/xml")
				_ = xml.NewEncoder(w).Encode(resp)
			})
			res := c.DeleteObjects(context.Background(), "bucket", sel)
			mu.Lock()
			matched := len(batches) == 2 && batches[0] == 1000 && batches[1000] == 5
			got := fmt.Sprint(batches)
			mu.Unlock()
			if !matched || len(res) != 1005 {
				t.Fatalf("batches=%s results=%d, want map[0:1000 1000:5] and 1005", got, len(res))
			}
			fails := 0
			if partial {
				fails = 3
			}
			assertCounts(t, res, 1005-fails, fails, 0, 0)
			for i, r := range res {
				if r.Key != sel[i].Key || r.VersionID != sel[i].VersionID {
					t.Fatalf("item %d lost identity/order", i)
				}
				if partial && (i == 7 || i == 998 || i == 1002) && (r.Status != DeleteFailed || r.Code != "AccessDenied" || r.Message != fmt.Sprintf("failure-%d", i)) {
					t.Fatalf("failure %d not reported: %+v", i, r)
				}
			}
		})
	}
}

func TestDeleteObjectsBatchBoundaries(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 1000, 1001, 2001} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			// Batches are keyed by their first version ID, so an SDK retry of
			// the same batch after a transient transport error is not counted twice.
			var mu sync.Mutex
			batches := map[string]int{}
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Objects []xmlItem `xml:"Object"`
				}
				_ = xml.NewDecoder(r.Body).Decode(&body)
				if len(body.Objects) > 0 {
					mu.Lock()
					batches[body.Objects[0].VersionID] = len(body.Objects)
					mu.Unlock()
				}
				var resp struct {
					XMLName xml.Name  `xml:"DeleteResult"`
					Deleted []xmlItem `xml:"Deleted"`
				}
				resp.Deleted = body.Objects
				_ = xml.NewEncoder(w).Encode(resp)
			})
			res := c.DeleteObjects(context.Background(), "bucket", ids(n))
			assertCounts(t, res, n, 0, 0, 0)
			mu.Lock()
			defer mu.Unlock()
			total := 0
			for _, size := range batches {
				if size > 1000 {
					t.Fatalf("batch of %d objects exceeds 1000", size)
				}
				total += size
			}
			if want := (n + 999) / 1000; len(batches) != want || total != n {
				t.Fatalf("batches=%v want %d batches covering %d objects", batches, want, n)
			}
		})
	}
}

func TestDeleteObjectsInvalidAndDuplicateInput(t *testing.T) {
	var sent []xmlItem
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Objects []xmlItem `xml:"Object"`
		}
		_ = xml.NewDecoder(r.Body).Decode(&body)
		sent = body.Objects
		fmt.Fprint(w, `<DeleteResult><Deleted><Key>a</Key><VersionId>1</VersionId></Deleted></DeleteResult>`)
	})
	res := c.DeleteObjects(context.Background(), "bucket", []ObjectID{{"a", "1"}, {"", "x"}, {"a", "1"}})
	if len(sent) != 1 {
		t.Fatalf("duplicates or empty keys were sent: %+v", sent)
	}
	if res[0].Status != DeleteSucceeded || res[2].Status != DeleteSucceeded || res[1].Status != DeleteFailed || res[1].Code != "InvalidArgument" {
		t.Fatalf("%+v", res)
	}
	assertCounts(t, (&Client{}).DeleteObjects(context.Background(), "", ids(2)), 0, 2, 0, 0)
	if r := (&Client{}).DeleteObjects(context.Background(), "b", nil); len(r) != 0 {
		t.Fatal("empty input produced results")
	}
}

func TestDeleteObjectsCancellation(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		assertCounts(t, (&Client{}).DeleteObjects(ctx, "b", ids(2005)), 0, 0, 0, 2005)
	})
	t.Run("during", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Objects []xmlItem `xml:"Object"`
			}
			_ = xml.NewDecoder(r.Body).Decode(&body)
			// The second batch (it starts at index 1000) cancels. It is told
			// by its content, not by being the second request: the SDK may
			// resend the first batch, which must still be answered.
			if len(body.Objects) > 0 && body.Objects[0].VersionID == "v-1000" {
				cancel()
				return
			}
			var resp struct {
				XMLName xml.Name  `xml:"DeleteResult"`
				Deleted []xmlItem `xml:"Deleted"`
			}
			resp.Deleted = body.Objects
			_ = xml.NewEncoder(w).Encode(resp)
		})
		res := c.DeleteObjects(ctx, "b", ids(3005))
		assertCounts(t, res, 1000, 0, 1000, 1005)
		if res[1500].Status != DeleteUnknown || res[2500].Status != DeleteUnprocessed {
			t.Fatalf("wrong chunk statuses: %v %v", res[1500].Status, res[2500].Status)
		}
	})
}

// A chunk the service refused with a 4xx is definitively failed (nothing was
// deleted); later chunks are still attempted when not cancelled.
func TestDeleteObjectsChunkErrorContinues(t *testing.T) {
	t.Parallel()
	var refusals atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Objects []xmlItem `xml:"Object"`
		}
		_ = xml.NewDecoder(r.Body).Decode(&body)
		// The first batch is refused, every time it comes (see "during").
		if len(body.Objects) > 0 && body.Objects[0].VersionID == "v-0000" {
			refusals.Add(1)
			w.WriteHeader(403)
			fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>no</Message></Error>`)
			return
		}
		var resp struct {
			XMLName xml.Name  `xml:"DeleteResult"`
			Deleted []xmlItem `xml:"Deleted"`
		}
		resp.Deleted = body.Objects
		_ = xml.NewEncoder(w).Encode(resp)
	})
	res := c.DeleteObjects(context.Background(), "b", ids(1500))
	if refusals.Load() > 1 {
		// A broken connection made the SDK resend the batch (see testClient):
		// the refusal then answers a resend, which proves nothing.
		assertCounts(t, res, 500, 0, 1000, 0)
		if res[0].Code != "RequestSentMoreThanOnce" {
			t.Fatalf("%+v", res[0])
		}
		return
	}
	assertCounts(t, res, 500, 1000, 0, 0)
	if res[0].Status != DeleteFailed || res[0].Code != "AccessDenied" || !strings.Contains(res[0].Message, "no") {
		t.Fatalf("%+v", res[0])
	}
}

// Transient failures use the standard SDK retryer (3 attempts) for DeleteObjects too.
func TestDeleteObjectsRetriesTransientErrors(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			fmt.Fprint(w, `<Error><Code>SlowDown</Code><Message>retry</Message></Error>`)
			return
		}
		fmt.Fprint(w, `<DeleteResult><Deleted><Key>key</Key><VersionId>v</VersionId></Deleted></DeleteResult>`)
	})
	res := c.DeleteObjects(context.Background(), "b", []ObjectID{{"key", "v"}})
	assertCounts(t, res, 1, 0, 0, 0)
	if calls.Load() != 3 {
		t.Fatalf("attempts=%d, want 3", calls.Load())
	}
	calls.Store(-100)
	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
		fmt.Fprint(w, `<Error><Code>SlowDown</Code></Error>`)
	})
	calls.Store(0)
	assertCounts(t, c.DeleteObjects(context.Background(), "b", ids(1)), 0, 0, 1, 0)
	if calls.Load() != 3 {
		t.Fatalf("persistent failure attempts=%d, want 3", calls.Load())
	}
}

func TestReconcileMalformedResponses(t *testing.T) {
	for _, mode := range []string{"nil", "missing", "duplicate-success", "duplicate-error", "contradictory", "wrong-version", "missing-version", "unexpected"} {
		t.Run(mode, func(t *testing.T) {
			sel := ids(5)
			chunk := make([]DeleteResult, len(sel))
			index := map[ObjectID][]int{}
			out := &s3.DeleteObjectsOutput{}
			for i, id := range sel {
				chunk[i] = DeleteResult{Key: id.Key, VersionID: id.VersionID}
				index[id] = []int{i}
				out.Deleted = append(out.Deleted, types.DeletedObject{Key: aws.String(id.Key), VersionId: aws.String(id.VersionID)})
			}
			first := out.Deleted[0]
			switch mode {
			case "nil":
				out = nil
			case "missing":
				out.Deleted = out.Deleted[1:]
			case "duplicate-success":
				out.Deleted = append(out.Deleted, first)
			case "duplicate-error":
				out.Deleted = out.Deleted[1:]
				e := types.Error{Key: first.Key, VersionId: first.VersionId, Code: aws.String("AccessDenied")}
				out.Errors = []types.Error{e, e}
			case "contradictory":
				out.Errors = []types.Error{{Key: first.Key, VersionId: first.VersionId, Code: aws.String("AccessDenied")}}
			case "wrong-version":
				out.Deleted[0].VersionId = aws.String("not-selected")
			case "missing-version":
				out.Deleted[0].VersionId = nil
			case "unexpected":
				out.Deleted = append(out.Deleted, types.DeletedObject{Key: aws.String("unselected"), VersionId: aws.String("v")})
			}
			reconcileDelete(chunk, index, out)
			switch mode {
			case "nil":
				assertCounts(t, chunk, 0, 0, 5, 0)
			case "unexpected":
				assertCounts(t, chunk, 5, 0, 0, 0) // extra ack is ignored, never invents an item
			default:
				assertCounts(t, chunk, 4, 0, 1, 0)
				if chunk[0].Status != DeleteUnknown {
					t.Fatalf("ambiguous item became success/failure: %+v", chunk[0])
				}
			}
		})
	}
}

func TestDeleteWithoutVersionIDAcknowledged(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<DeleteResult><Deleted><Key>plain</Key></Deleted></DeleteResult>`)
	})
	assertCounts(t, c.DeleteObjects(context.Background(), "b", []ObjectID{{Key: "plain"}}), 1, 0, 0, 0)
}

// 4xx answers to the whole request mean nothing was deleted (failed); 5xx and
// transport errors leave the outcome open (unknown).
func TestFxDeleteObjectsWholeRequestRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		want   DeleteStatus
	}{
		{"403", 403, "AccessDenied", DeleteFailed},
		{"400", 400, "MalformedXML", DeleteFailed},
		{"404", 404, "NoSuchBucket", DeleteFailed},
		{"500", 500, "InternalError", DeleteUnknown},
		{"503", 503, "SlowDown", DeleteUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `<Error><Code>%s</Code><Message>injected</Message></Error>`, tc.code)
			})
			res := c.DeleteObjects(context.Background(), "b", ids(3))
			want := tc.want
			if want == DeleteFailed && calls.Load() > 1 {
				want = DeleteUnknown // a broken connection made the SDK resend (see testClient)
			}
			for i, r := range res {
				if r.Status != want {
					t.Fatalf("item %d: %+v, want %s", i, r, tc.want)
				}
				if want == DeleteFailed && (r.Code != tc.code || !strings.Contains(r.Message, "injected")) {
					t.Fatalf("item %d lost the service's code/message: %+v", i, r)
				}
			}
		})
	}
}

func TestFxDeleteObjectsTransportErrorIsUnknown(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler) // drop the connection without an answer
	})
	res := c.DeleteObjects(context.Background(), "b", ids(2))
	assertCounts(t, res, 0, 0, 2, 0)
}

// A 4xx proves nothing was deleted only when it answers the first attempt.
// Here the service executes the first request, the connection breaks before
// the answer arrives, the SDK resends, and the resend is refused (as with an
// expired session token): the objects may be gone, so the outcome is unknown.
func TestDeleteObjectsRefusedResendIsUnknown(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			panic(http.ErrAbortHandler) // executed, but the answer is lost
		}
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>ExpiredToken</Code><Message>The provided token has expired.</Message></Error>`)
	})
	res := c.DeleteObjects(context.Background(), "b", ids(4))
	assertCounts(t, res, 0, 0, 4, 0)
	for i, r := range res {
		if r.Code != "RequestSentMoreThanOnce" || !strings.Contains(r.Message, "sent 2 times") || !strings.Contains(r.Message, "ExpiredToken") {
			t.Fatalf("item %d: %+v", i, r)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("attempts=%d, want 2", calls.Load())
	}
}

// A 4xx answering the only attempt still means nothing was deleted.
func TestDeleteObjectsSingleRefusalIsFailed(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`)
	})
	res := c.DeleteObjects(context.Background(), "b", ids(4))
	if calls.Load() != 1 {
		t.Skipf("the connection broke and the SDK resent the request (%d attempts)", calls.Load())
	}
	assertCounts(t, res, 0, 4, 0, 0)
	if res[0].Code != "AccessDenied" || res[0].Message != "denied" {
		t.Fatalf("%+v", res[0])
	}
}
