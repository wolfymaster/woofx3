package repository

import (
	"slices"
	"testing"
)

func TestNamesFor(t *testing.T) {
	cases := []struct {
		name  string
		input []string
		want  []string
	}{
		{"legacy name", []string{"channel.cheer"}, []string{"bits.cheered", "channel.cheer"}},
		{"canonical name", []string{"bits.cheered"}, []string{"bits.cheered", "channel.cheer"}},
		{"both spellings of one name", []string{"channel.cheer", "bits.cheered"}, []string{"bits.cheered", "channel.cheer"}},
		{"name without a rename", []string{"custom.unmapped"}, []string{"custom.unmapped"}},
		{"several names", []string{"channel.raid", "channel.follow"}, []string{"raid.received", "channel.raid", "follow.received", "channel.follow"}},
		{"none", nil, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := namesFor(c.input...); !slices.Equal(got, c.want) {
				t.Errorf("namesFor(%v) = %v, want %v", c.input, got, c.want)
			}
		})
	}
}
