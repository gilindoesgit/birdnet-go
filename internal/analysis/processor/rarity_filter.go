package processor

import (
	"fmt"
	"math"
	"time"

	"github.com/tphakala/birdnet-go/internal/conf"
)

// Discard reasons for a pending detection that did not reach its confirmation count.
// They prefix the discard_detection log's reason, which the detection events API
// aggregates, so a rarity rejection is reported separately from a false positive.
const (
	reasonFalsePositive = "false positive"
	reasonRarityFilter  = "rarity filter"
)

// minDetectionRequirement is the confirmation count a pending detection must reach,
// and whether the rarity filter raised it above the false positive filter's count.
type minDetectionRequirement struct {
	count         int
	rarityApplied bool
}

// discardReason formats the discard reason for a detection that matched only
// matched times against this requirement.
func (r minDetectionRequirement) discardReason(matched int) string {
	reason := reasonFalsePositive
	if r.rarityApplied {
		reason = reasonRarityFilter
	}
	return fmt.Sprintf("%s, matched %d/%d times", reason, matched, r.count)
}

// rarityMinDetections resolves the minimum confirmation count the rarity filter
// requires for a species with the given occurrence probability. The strictest
// requirement among every band the occurrence falls under applies, so the result
// depends on neither the order of rf.Bands nor on the counts decreasing as the
// occurrence bounds grow. Taking the tightest band's count alone would let a
// non-monotonic configuration (which validation accepts, since only the bounds must
// be distinct) require FEWER confirmations for a rarer species than for a commoner
// one: with bands {0.10: 2} and {0.90: 5}, an occurrence of 0.05 matches both and
// would take 2, while 0.5 matches only the second and takes 5.
//
// Returns 0 (no override) when the filter is disabled, when no band matches, or when
// the occurrence is not a genuine score (occurrenceValid false, or NaN), i.e. the
// detection carries the synthetic zero from a missing location or range filter, so
// "no data" is never mistaken for "extremely rare" (#3935).
//
// It also returns 0 for a species the user named in realtime.species.include. A
// species goes on that list precisely because it is rare where the user listens, so
// its occurrence score is low and the strictest band would claim it: applying the
// filter there would hold back the detections the include list exists to admit, and
// would silently change what force-including a species does.
func rarityMinDetections(rf *conf.RarityFilterSettings, occurrenceValid, manuallyIncluded bool, occurrence float64) int {
	if !rf.Enabled || !occurrenceValid || manuallyIncluded || math.IsNaN(occurrence) {
		return 0
	}

	minDetections := 0
	for _, band := range rf.Bands {
		// A non-finite bound never describes a band: occurrence >= NaN is false, so a
		// NaN-bounded band would otherwise match every species. ValidateSettings
		// rejects these, so this only guards structs built in code.
		if math.IsNaN(band.MaxOccurrence) {
			continue
		}
		if occurrence >= band.MaxOccurrence {
			continue
		}
		if band.MinDetections > minDetections {
			minDetections = band.MinDetections
		}
	}
	return minDetections
}

// effectiveMinDetections returns the confirmation count a pending detection must reach
// before it is accepted: the false positive filter's count for the item's model,
// raised to the rarity filter's count when that is higher. The rarity filter never
// lowers the count, and it skips every bat-group model, whose species the range filter
// does not score, and every species the user force-included.
func effectiveMinDetections(settings *conf.Settings, item *PendingDetection, baseOverlap time.Duration) minDetectionRequirement {
	fpCount := MinDetectionsForModel(settings, item.BestModelID, baseOverlap)
	if isBatGroupModel(item.BestModelID) {
		return minDetectionRequirement{count: fpCount}
	}

	result := &item.Detection.Result
	rarityCount := rarityMinDetections(&settings.Realtime.RarityFilter,
		result.OccurrenceValid, result.SpeciesManuallyIncluded, result.Occurrence)
	if rarityCount > fpCount {
		return minDetectionRequirement{count: rarityCount, rarityApplied: true}
	}
	return minDetectionRequirement{count: fpCount}
}
