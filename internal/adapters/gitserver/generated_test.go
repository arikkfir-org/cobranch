package gitserver

import (
	"fmt"
	"slices"
	"testing"
)

func TestHeadReads(t *testing.T) {
	t.Parallel()
	many := map[string]int64{}
	var objects, wholeObjects []string
	for i := range headLargeCount + 1 {
		object := fmt.Sprintf("large%d", i)
		objects, many[object] = append(objects, object), headWholeBytes+1
	}
	for i := range headBatchBytes/headWholeBytes + 1 {
		object := fmt.Sprintf("small%d", i)
		objects, many[object] = append(objects, object), headWholeBytes
		wholeObjects = append(wholeObjects, object)
	}
	tests := []struct {
		name                 string
		objects              []string
		sizes                map[string]int64
		wantWhole, wantLarge []string
	}{
		{name: "small objects whole, larger ones alone", objects: []string{"a", "b", "c", "d"},
			sizes:     map[string]int64{"a": 0, "b": headWholeBytes, "c": headWholeBytes + 1, "d": headLargeBytes},
			wantWhole: []string{"a", "b"}, wantLarge: []string{"c", "d"}},
		{name: "no read of an object past the largest", objects: []string{"a", "b"}, sizes: map[string]int64{"a": headLargeBytes + 1, "b": 1},
			wantWhole: []string{"b"}},
		{name: "an object of two files read once", objects: []string{"a", "b", "a", "b"}, sizes: map[string]int64{"a": 1, "b": headLargeBytes},
			wantWhole: []string{"a"}, wantLarge: []string{"b"}},
		{name: "no read of an object git didn't find", objects: []string{"a", "b"}, sizes: map[string]int64{"b": 1}, wantWhole: []string{"b"}},
		{name: "small objects past the batch's bytes read alone, and only so many read alone", objects: objects, sizes: many,
			wantWhole: wholeObjects[:len(wholeObjects)-1], wantLarge: objects[:headLargeCount]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			whole, large := headReads(tt.objects, tt.sizes)
			if !slices.Equal(whole, tt.wantWhole) || !slices.Equal(large, tt.wantLarge) {
				t.Errorf("headReads() = %v, %v, want %v, %v", whole, large, tt.wantWhole, tt.wantLarge)
			}
		})
	}
}
