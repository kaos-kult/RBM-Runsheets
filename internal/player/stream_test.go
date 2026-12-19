package player

import (
	"testing"

	"rbm/internal/model"
)

func testClip(id string, secs float64) *Clip {
	return &Clip{Rec: &model.Recording{ID: id}, pcm: make([]float32, int(secs*Rate)*2)}
}

// drain reads the stream to the end and returns its item-end events.
func drain(s *Stream, ev <-chan ItemEvent, stopAt int, stop func()) []ItemEvent {
	buf := make([]byte, 8*Rate/10) // 100 ms
	var ends []ItemEvent
	read := 0
	for {
		n, err := s.Read(buf)
		read += n / 8
		if stop != nil && read >= stopAt {
			stop()
			stop = nil
		}
		for len(ev) > 0 {
			if e, ok := <-ev; ok && !e.Started {
				ends = append(ends, e)
			}
		}
		if err != nil {
			for e := range ev {
				if !e.Started {
					ends = append(ends, e)
				}
			}
			return ends
		}
	}
}

// Emergency stop, first press: the item on air finishes, nothing else plays.
func TestStopAfterCurrentFinishesTheItem(t *testing.T) {
	s, ev := NewStream([]*Clip{testClip("A", 30), testClip("B", 30), testClip("C", 30)})
	ends := drain(s, ev, Rate*10, s.StopAfterCurrent)
	if len(ends) != 1 || ends[0].Clip.Rec.ID != "A" || !ends[0].Completed {
		t.Fatalf("want only A, played in full: %+v", ends)
	}
}

// A sponsor cut in its last seconds went to air: it counts.
func TestCutInTheLastSecondsCounts(t *testing.T) {
	s, ev := NewStream([]*Clip{testClip("A", 30), testClip("B", 30)})
	ends := drain(s, ev, Rate*29, s.Stop)
	if len(ends) != 1 || !ends[0].Completed {
		t.Fatalf("cut with 1 s of 30 left should count: %+v", ends)
	}
	s, ev = NewStream([]*Clip{testClip("A", 30), testClip("B", 30)})
	ends = drain(s, ev, Rate*20, s.Stop)
	if len(ends) != 1 || ends[0].Completed {
		t.Fatalf("cut with 10 s left must not count: %+v", ends)
	}
}
