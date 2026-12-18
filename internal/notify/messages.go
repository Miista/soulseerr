package notify

import (
	"strings"

	"github.com/Miista/soulseerr/internal/requests"
)

// Event is something that happened to a request.
type Event struct {
	Type    Type
	Request requests.Record
	// Actor is who did it: the approver who approved or declined. For Pending it is
	// the person who asked. They are never told about their own action.
	Actor requests.Person
}

// Audience is who a message is written for.
type Audience int

const (
	// Shared is the channel approvers subscribe to: it says who asked.
	Shared Audience = iota
	// Requester is the person whose request it is: it speaks to them.
	Requester
)

// Compose writes the notification for an event: a title, a body, and where a tap
// should lead. appURL, when set, is where soulseerr is reached.
func Compose(e Event, who Audience, appURL string, poster bool) Message {
	r := e.Request
	m := Message{}
	artist := r.Artist
	switch e.Type {
	case Pending:
		m.Title = "New request: " + r.Subject()
		m.Body = artist + "\nAsked by " + r.Requester.Name + ". Waiting for approval."
		m.Click = link(appURL, "#/approvals")
	case AutoApproved:
		m.Title = "Approved automatically: " + r.Subject()
		m.Body = artist + "\nRequested by " + r.Requester.Name + ", who can approve their own requests."
		m.Click = albumLink(appURL, r)
	case Approved:
		m.Title = "Approved: " + r.Subject()
		m.Body = artist + "\n" + e.Actor.Name + " approved it."
		if who == Shared {
			m.Body = artist + "\n" + e.Actor.Name + " approved " + r.Requester.Name + "'s request."
		}
		m.Click = albumLink(appURL, r)
	case Declined:
		m.Title = "Declined: " + r.Subject()
		m.Body = artist + "\n" + e.Actor.Name + " declined it."
		if who == Shared {
			m.Body = artist + "\n" + e.Actor.Name + " declined " + r.Requester.Name + "'s request."
		}
		if r.DeclineReason != "" {
			m.Body += "\nReason: " + r.DeclineReason
		}
		m.Click = link(appURL, "#/requests")
	case Failed:
		// It stands for the approval as well, so it says that first.
		m.Title = "Approved, starting later: " + r.Subject()
		m.Body = artist + "\nIt was approved and is in SoulSync, which was busy, so it starts with SoulSync's next run."
		m.Click = albumLink(appURL, r)
	}
	if poster {
		m.Attach = coverOf(r)
	}
	return m
}

// coverOf is the album's cover for the notification: its cover in the catalogue
// it was requested from, or, for a request stored before soulseerr searched
// through SoulSync, the Cover Art Archive's for its MusicBrainz release group.
func coverOf(r requests.Record) string {
	if r.Wish != nil && r.Wish.Cover != "" {
		return r.Wish.Cover
	}
	if rg := r.ReleaseGroup(); rg != "" && (r.Wish == nil || r.Wish.Source == "") && !strings.Contains(rg, ":") {
		return "https://images.lidarr.audio/cache/https://coverartarchive.org/release-group/" + rg + "/front-500"
	}
	return ""
}

// albumLink opens the album's sheet, or for a playlist the requests page. The ID was checked when the request
// was made (letters, digits, dashes and a colon), so nothing in it can break out of the address.
func albumLink(appURL string, r requests.Record) string {
	if r.AlbumID == "" {
		return ""
	}
	rg := r.ReleaseGroup()
	if rg == "" {
		return link(appURL, "#/requests") // a playlist has no page of its own
	}
	return link(appURL, "#album="+rg)
}

// link joins the application's address and a page, or is empty when the address
// is not set (a message without a link is better than one with a broken link).
func link(appURL, fragment string) string {
	appURL = strings.TrimRight(strings.TrimSpace(appURL), "/")
	if appURL == "" {
		return ""
	}
	return appURL + "/" + fragment
}
