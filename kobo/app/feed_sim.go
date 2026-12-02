//go:build sim

package main

import "encoding/json"

// A sample feed and one agent note, so the home screen and the reader's note
// marks can be drawn off-device when no synced library is loaded.
func simFeed() {
	if len(feed) > 0 {
		return
	}
	json.Unmarshal([]byte(`[
	 {"id":"c0","agent":"grokbot","agent_name":"GrokBot","kind":"weather","title":"Weather","text":"",
	  "body":{"place":"Wellington","unit":"C","now":{"temp":14,"condition":"showers","feels_like":11},
	   "today":{"high":16,"low":9,"rain_chance":70,"summary":"Showers easing by evening, northerly strengthening."},
	   "hours":[{"time":"12","temp":15,"condition":"showers"},{"time":"14","temp":16,"condition":"rain"},{"time":"16","temp":15,"condition":"cloudy"},{"time":"18","temp":13,"condition":"partly_cloudy"},{"time":"20","temp":11,"condition":"clear"},{"time":"22","temp":10,"condition":"wind"}],
	   "days":[{"day":"Wed","high":17,"low":10,"condition":"partly_cloudy"},{"day":"Thu","high":19,"low":11,"condition":"clear"},{"day":"Fri","high":15,"low":9,"condition":"storm"},{"day":"Sat","high":12,"low":6,"condition":"snow"},{"day":"Sun","high":14,"low":8,"condition":"fog"}],
	   "updated":"07:10"},"actions":["dismiss"]},
	 {"id":"c1","agent":"grokbot","agent_name":"GrokBot","kind":"brief","title":"Morning","text":"",
	  "body":{"text":"Two things worth your attention today: the council meeting moved to 3pm, and the fraud thread has a new piece that contradicts the one you highlighted on Sunday."},"actions":["dismiss"]},
	 {"id":"c2","agent":"grokbot","agent_name":"GrokBot","kind":"agenda","title":"Today","text":"",
	  "body":{"rows":[{"time":"09:30","label":"Standup"},{"time":"12:00","label":"Lunch with Anna","detail":"Fidel's, Cuba St"},{"time":"15:00","label":"Council meeting"}]},"actions":["dismiss"]},
	 {"id":"c3","agent":"claude","agent_name":"Claude","kind":"list","title":"To do","text":"",
	  "body":{"checkable":true,"items":[{"id":"a","text":"Reply to Sam about Thursday"},{"id":"b","text":"Order stylus nibs","checked":true},{"id":"c","text":"Review the design doc Claude Code sent"}]},"actions":["check","dismiss"]},
	 {"id":"c4","agent":"curator","agent_name":"Curator","kind":"document","title":"Read before Thursday","text":"",
	  "body":{"article_id":"`+articles[0].ID+`","reason":"It is the short one that frames the other two in the thread."},"actions":["open","dismiss"]},
	 {"id":"c5","agent":"grokbot","agent_name":"GrokBot","kind":"question","title":"Keep sending the weekly digest?","text":"",
	  "body":{"question":"You opened two of the last six.","choices":["Yes","Shorter","Stop"],"allow_text":true},"actions":["answer","dismiss"]},
	 {"id":"c6","agent":"curator","agent_name":"Curator","kind":"quote","title":"From last week","text":"",
	  "body":{"article_id":"`+articles[0].ID+`","text":"Maintenance is invisible precisely when it is done well."},"actions":["open","dismiss"]},
	 {"id":"c7","agent":"grokbot","agent_name":"GrokBot","kind":"list","title":"Open loops","text":"",
	  "body":{"checkable":true,"items":[{"id":"a","text":"Expo blurb: ask Raymond today; the ready reply is drafted"},{"id":"b","text":"Send the pricing sheet (it closes the credit note)"},{"id":"c","text":"Reply with the last day before Christmas and the date you reopen"},{"id":"d","text":"Tech setup: which Linux distro, and is Docker installed?"}]},"actions":["check","dismiss"]},
	 {"id":"c8","agent":"claude","agent_name":"Claude","kind":"brief","title":"Obstacle: today's chapter","text":"",
	  "body":{"text":"One chapter is enough. Coming up: Control Your Emotions, Practice Objectivity, Is It Up to You? Take one question in with you:\n– What about being sick am I treating as a disaster, when it's really just a fact?\n– Describe today's energy the way a doctor would. No judgement, just the reading.\n– Of what's weighing on me this week, which part is actually mine to act on?"},"actions":["dismiss"]}
	]`), &feed)
	s, e := 30, 44
	n := AgentNote{ID: "n1", Article: articles[0].ID, Author: "grokbot", Start: &s, End: &e, Para: new(int),
		Text: "the actual substance of software work", Anchor: "exact", CreatedAt: "2026-12-01T00:00:00Z"}
	n.Note.Text = "This is the same claim the SRE book makes in chapter 5 — worth comparing how each measures it."
	agentNotes = map[string][]AgentNote{articles[0].ID: {n}}
}

// simBusyFeed is a heavy day: the sample feed and six more short cards, to
// see the Today pages pack (pairs, stacked columns, cards brought up).
func simBusyFeed(base []Card) []Card {
	var more []Card
	json.Unmarshal([]byte(`[
	 {"id":"b1","agent":"grokbot","agent_name":"GrokBot","kind":"brief","title":"Bins","body":{"text":"Recycling week: out tonight."},"actions":["dismiss"]},
	 {"id":"b2","agent":"claude","agent_name":"Claude","kind":"agenda","title":"Tomorrow","body":{"rows":[{"time":"08:00","label":"Dentist"},{"time":"13:00","label":"Call with Hyde"}]},"actions":["dismiss"]},
	 {"id":"b3","agent":"curator","agent_name":"Curator","kind":"list","title":"Unread from this week","body":{"items":[{"id":"x","text":"The Protocol Is the Product"},{"id":"y","text":"Local-First, Ten Years On"}]},"actions":["dismiss"]},
	 {"id":"b4","agent":"claude","agent_name":"Claude","kind":"question","title":"What should tomorrow's brief cover?","body":{"allow_text":true},"actions":["answer","dismiss"]},
	 {"id":"b5","agent":"grokbot","agent_name":"GrokBot","kind":"brief","title":"Birthdays","body":{"text":"None today. Anna's is on Saturday."},"actions":["dismiss"]},
	 {"id":"b6","agent":"claude","agent_name":"Claude","kind":"brief","title":"Inbox","body":{"text":"Three replies waiting, one of them from Karen about the Expo blurb. Nothing urgent before noon."},"actions":["dismiss"]}
	]`), &more)
	return append(append([]Card{}, base...), more...)
}

// simHabitFeed: a reading habit, a highlight with a question to answer, and a
// chapter to start (FEED-06, FEED-09), as the server sends them.
func simHabitFeed() []Card {
	var out []Card
	json.Unmarshal([]byte(`[
	 {"id":"h1","agent":"claude","agent_name":"Claude","kind":"progress","title":"The Obstacle Is the Way",
	  "body":{"goal":"One chapter a day","article_id":"`+articles[0].ID+`","min_minutes":10,"window":7,
	   "log":[{"date":"2026-11-26","day":"Thu","done":true},{"date":"2026-11-27","day":"Fri","done":false},
	    {"date":"2026-11-28","day":"Sat","done":true},{"date":"2026-11-29","day":"Sun","done":true},
	    {"date":"2026-11-30","day":"Mon","done":false},{"date":"2026-12-01","day":"Tue","done":true},
	    {"date":"2026-12-02","day":"Wed","done":false,"today":true}],
	   "done_days":4,"streak":1,"pct":42},"actions":["open","dismiss"]},
	 {"id":"h2","agent":"claude","agent_name":"Claude","kind":"quote","title":"Obstacle: Control Your Emotions",
	  "body":{"article_id":"`+articles[0].ID+`","text":"There is always a countermove, always an escape or a way through, so there is no reason to get worked up.",
	   "note":"Your highlight from Sunday.","question":"What's today's countermove?"},"actions":["open","answer","dismiss"]},
	 {"id":"h3","agent":"grokbot","agent_name":"Whip · GrokBot","kind":"document","title":"Start chapter 4",
	  "body":{"article_id":"`+articles[0].ID+`","reason":"Practice Objectivity. About twelve minutes.","block":6},"actions":["open","dismiss"]}
	]`), &out)
	return out
}
