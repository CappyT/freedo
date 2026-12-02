package radio

import (
	"sync"
	"time"

	"freedo/cc1101"
)

// LinkWindow is the time that the link counts cover.
const LinkWindow = time.Hour

// LinkCount is the CSL jobs to one device that reached the air in the last
// LinkWindow, one for each csl tx line with frames sent, and the ones among them
// that the device acknowledged at MAC level.
type LinkCount struct {
	Tx    int
	Acked int
}

// linkBucket counts the jobs of one minute, numbered from the Unix epoch.
type linkBucket struct {
	minute int64
	LinkCount
}

// linkCounters is embedded in Live. links holds, per destination short address,
// the buckets of the last LinkWindow, oldest first.
type linkCounters struct {
	linkMu sync.Mutex
	links  map[string][]linkBucket
}

const linkBroadcast = "ffff"

// countLink adds a CSL job to the counts of the device that its frame
// addresses. A job that sent no frame and a broadcast count for nothing.
func (c *linkCounters) countLink(frame []byte, result *cc1101.CSLTxResult, now time.Time) {
	short := cslShort(frame)
	if result == nil || result.Sent == 0 || len(frame) < 5 || short == linkBroadcast {
		return
	}
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	if c.links == nil {
		c.links = make(map[string][]linkBucket)
	}
	minute := now.Unix() / 60
	buckets := freshLinkBuckets(c.links[short], minute)
	if n := len(buckets); n == 0 || buckets[n-1].minute != minute {
		buckets = append(buckets, linkBucket{minute: minute})
	}
	last := &buckets[len(buckets)-1]
	last.Tx++
	if result.Ack != nil {
		last.Acked++
	}
	c.links[short] = buckets
}

// freshLinkBuckets drops the buckets that left the window at minute. A bucket
// after minute means that the clock stepped back: the ages of the buckets are
// then unknown, and the counts start again.
func freshLinkBuckets(buckets []linkBucket, minute int64) []linkBucket {
	if n := len(buckets); n > 0 && buckets[n-1].minute > minute {
		return buckets[:0]
	}
	oldest := minute - int64(LinkWindow/time.Minute)
	n := 0
	for n < len(buckets) && buckets[n].minute <= oldest {
		n++
	}
	return buckets[n:]
}

// linkCounts sums the window at now per device, and forgets a device with no
// job left in it.
func (c *linkCounters) linkCounts(now time.Time) map[string]LinkCount {
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	out := make(map[string]LinkCount, len(c.links))
	for short, buckets := range c.links {
		buckets = freshLinkBuckets(buckets, now.Unix()/60)
		if len(buckets) == 0 {
			delete(c.links, short)
			continue
		}
		c.links[short] = buckets
		var sum LinkCount
		for _, b := range buckets {
			sum.Tx += b.Tx
			sum.Acked += b.Acked
		}
		out[short] = sum
	}
	return out
}

// LinkCounts returns the link counts by destination short address, a copy.
func (r *Live) LinkCounts() map[string]LinkCount { return r.linkCounts(r.now()) }
