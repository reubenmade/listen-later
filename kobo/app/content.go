package main

import (
	"image"
	"image/color"
)

// Mock data — all of this becomes server-provided JSON later. The articles
// are fake but written as real prose: the point of this build is testing
// interaction patterns and typography, and lorem ipsum hides both.

var mockEvents = []string{
	"09:30  Standup call",
	"12:00  Lunch with Anna",
	"15:00  Homeserver maintenance window",
	"19:30  Gym",
}

var mockTodos = []string{
	"Fix cleanup cron on listen-later",
	"Read chapter 4 of current book",
	"Order stylus nibs",
	"Water the plants",
}

var mockReads = []struct {
	Title string
	Pct   int
}{
	{"The Shallows — Nicholas Carr", 62},
	{"How Buildings Learn — Stewart Brand", 18},
}

var mockLoop = []struct{ Text, Src string }{
	{"We become, neurologically, what we think.", "The Shallows"},
	{"All buildings are predictions. All predictions are wrong.", "How Buildings Learn"},
	{"The best way to predict the future is to invent it.", "Alan Kay"},
}

type ArticleDef struct {
	AddedBy, AddedNote, ExpiresAt string // set when an agent sent it
	// Instant: an ephemeral document an agent pushed to the instants page
	// (instants.go). Never in `articles`. Saved: the owner chose "forever".
	Instant, Saved bool
	// Reactive: the spec this instant is drawn from (reactive.go); nil = plain text.
	Reactive *rxDoc

	ID       string
	Title    string
	Byline   string
	Mins     int    // read time
	Dek      string // one-line summary for the index
	Paras    []string
	FigAfter map[int]int // paragraph index -> figure style (built-in demo articles)

	// Synced documents (library.go). Paragraph N is server block N.
	Kind   string         // "article" | "book"
	Kinds  []string       // per paragraph: "p" | "h" | "li" | "quote" | "img" (nil = all "p")
	Levels []int          // heading level per paragraph (0 if not a heading)
	Imgs   map[int]string // paragraph index -> downloaded image file
	Words  int
	TOC    []tocEntry
	// Refs: per paragraph, the note references in it (see libBlock.Refs).
	Refs map[int][][4]int
	// Hrefs: per paragraph, the hyperlinks in its text. Tapping one peeks at
	// the page (web.go).
	Hrefs map[int][]libLink
	// SourceURL is where the document was saved from; Web is set on a page
	// being peeked at, not in the library: it is only looked at, or saved.
	SourceURL, Web string
	// WebFiles: the book files a looked-at page links to, and WebSearches its
	// search boxes (LINK-02). Only on a page being looked at.
	WebFiles    []webFile
	WebSearches []webSearch
	// Links: per paragraph, the place in another document a quoted passage
	// comes from (a daily brief's highlights, FEED-10). Tapping it peeks.
	Links map[int]docLink
	// Pages: a book's print edition (paper.go). Empty for articles.
	Pages []printPage
	// From the server: where it came from and its catalogue entry.
	Source   string
	Topics   []string
	Threads  []string
	DocType  string
	Summary  string
	Question string // asked on the page after the last page (reflect.go)
}

type tocEntry struct {
	Block int    `json:"block"`
	Title string `json:"title"`
}

func (d *ArticleDef) kindOf(pi int) string {
	if pi < len(d.Kinds) && d.Kinds[pi] != "" {
		return d.Kinds[pi]
	}
	return "p"
}

// IndexCategory is one page of the reading-queue index.
type IndexCategory struct {
	Label    string // small-caps category head
	Articles []int  // indexes into articles
}

var indexPages = []IndexCategory{
	{"Technology & Systems", []int{0, 1, 2, 3}},
	{"Essays & Ideas", []int{4, 5, 6, 7}},
	{"Science & Field Notes", []int{8, 9, 10, 11}},
}

var articles = []ArticleDef{
	{
		ID: "art-001", Title: "The Maintenance Mindset", Byline: "R. Vance", Mins: 9,
		Dek: "Why keeping things running is the real work of software, and why nobody writes it down.",
		Paras: []string{
			"Every piece of software you rely on is quietly decaying. Certificates expire, disks fill, APIs are deprecated, and the person who understood the deployment script changes jobs. The industry celebrates launches, but the actual substance of software work — the part that consumes most of the hours and nearly all of the judgement — is maintenance. We have almost no literature about it.",
			"Consider what a well-maintained system looks like from the outside: nothing. It looks like nothing happening. The backup restored, the queue drained, the cron job fired at four in the morning and nobody noticed. Maintenance is invisible precisely when it is done well, which is why organisations systematically underinvest in it, and why the people who are good at it are so hard to hire for.",
			"The maintenance mindset starts with a simple inversion: assume everything is already broken, and that your job is to discover how. A healthy dashboard is not evidence of a healthy system; it is evidence that your dashboard cannot see the failure yet. The mechanics who keep old aircraft flying call this ‘inspecting for condition’ — you do not ask whether the part has reached its replacement date, you look at the part.",
			"This mindset changes what you build. If you assume future-you will be debugging this at midnight, you write the log line now. If you assume the disk will fill, you decide today what gets deleted first. If you assume the dependency will break on upgrade, you pin it and write down why. None of this is glamorous, and all of it is the difference between a system that lasts a decade and one that lasts a quarter.",
			"There is a personal version of this too. Your notes, your files, your home server, your reading queue — they are all systems in slow decay. The half-organised archive is not a failure of discipline; it is the natural state of any system that receives more input than curation. The question is never how to stop the decay. It is which parts you choose to keep alive.",
			"The old joke says there are two kinds of software: the kind people complain about and the kind nobody uses. Maintenance work suggests a third kind — the kind that outlives its authors because someone, every year, quietly chose to keep it breathing. That choice, repeated, is the whole discipline.",
			"So praise the person who upgraded the database and nothing happened. Nothing happening was the achievement. It always is.",
		},
		FigAfter: map[int]int{2: 1},
	},
	{
		ID: "art-002", Title: "Small Computers, Long Thoughts", Byline: "M. Okafor", Mins: 7,
		Dek: "E-ink, single-purpose hardware, and the strange calm of machines that cannot interrupt you.",
		Paras: []string{
			"There is a category of computer that is getting quietly better while nobody watches: the small, slow, single-purpose machine. The e-reader that holds a charge for six weeks. The kitchen display that shows one recipe. The music player with no store attached. Their shared trait is not minimalism as an aesthetic — it is minimalism as a treaty. The device agrees, structurally, not to want anything from you.",
			"A phone is a negotiation you re-enter every time you unlock it. Every app on it was built by a team whose success is measured by how often you return. An e-ink tablet running one program is the opposite: it was finished when it shipped. Whatever attention you bring to it comes back to you, uncharged. This is why reading on e-ink feels different, and the slow refresh rate is only half the story.",
			"The other half is persistence. An e-ink screen keeps showing its last image with the power off. It behaves like paper: what you put there stays there, a small permanent fact in the room, not a feed that resets each morning. A device like this can hold your day — the agenda, the one quote worth rereading — the way a note pinned to the fridge does, and at exactly the same energy cost.",
			"We underestimate how much of our scattered attention is downstream of hardware that is capable of too much. A general-purpose screen is a promise that something better might be one tap away. A limited screen is a promise that it is not, and that whatever you are doing now is the whole menu. Limitation, chosen deliberately, is a feature you cannot install later in software.",
			"None of this argues against powerful computers. It argues for a division of labour: the fast machine for making things, the slow machine for reading and thinking, and a hard wall between them. The wall is the product. Every hole you drill in it — one more app, one more notification bridge — is paid for in exactly the currency you bought the slow machine to protect.",
			"The best technology criticism of the next decade may not be about what our machines can do, but about what we can get them to reliably refuse to do.",
		},
	},
	{
		ID: "art-003", Title: "The Protocol Is the Product", Byline: "J. Lindqvist", Mins: 11,
		Dek: "RSS outlived the companies that declared it dead. What open protocols know that platforms don't.",
		Paras: []string{
			"Google Reader was shut down in 2013, and the obituary for RSS was written the same afternoon. Eleven years later every podcast you listen to is delivered over RSS, unchanged, to hundreds of millions of people who have never heard the acronym. The lesson is not that RSS was lucky. It is that protocols and platforms age in opposite directions.",
			"A platform is strongest on the day it launches and decays from there: every quarter demands new engagement, which means new friction, which means the original clean deal with the user erodes. A protocol is weakest on the day it launches — no users, no tools — and compounds from there, because every independent implementation adds capability without asking permission from anyone.",
			"Podcasting is the clearest case study we have. Because the distribution layer was an open feed, no single company could ruin it: when one app got greedy, listeners moved, and their subscriptions moved with them. Attempts to enclose podcasting — exclusive shows, proprietary formats — have largely burned money against this simple fact. The feed remains the product, and the feed belongs to no one.",
			"The personal computing version of this insight is small and practical: when you choose where to keep things that matter — notes, articles, highlights, audio — prefer the format an unborn program can read. The plain file, the open feed, the boring database. Your future tools have not been written yet. A protocol is a promise to software that does not exist.",
			"There is a reason self-hosters gravitate to RSS, email, and files: these are the surviving species of an older internet ecology, selected for durability rather than growth. They are hard to monetise, which is precisely why they are still here, still boring, and still working.",
			"Platforms are how software gets popular. Protocols are how software gets old. Build your own systems on the things that get old.",
		},
	},
	{
		ID: "art-004", Title: "Local-First, Ten Years On", Byline: "S. Ahmadi", Mins: 8,
		Dek: "The research agenda that asked for software you could own — and what actually shipped.",
		Paras: []string{
			"When the local-first papers first circulated, they read as a manifesto against the cloud's quiet repossession of our documents: your data should live on your machine, sync should be a convenience rather than a leash, and the software you paid for should keep working when the company behind it does not. A decade on, it is worth auditing what happened.",
			"The honest answer is: less than hoped, more than nothing. Conflict-free replicated data types moved from exotic research to well-understood library code. A generation of note-taking tools shipped with genuine offline stores and sync as an afterthought rather than a foundation. The vocabulary changed sides — even cloud-native products now advertise ‘works offline’ the way cars advertise seatbelts.",
			"But the deeper property — software that survives its vendor — remains rare, because it is a business-model problem wearing a technical costume. Sync servers cost money, and a company whose product works perfectly without them has to invent a reason to be paid. The tools that truly deliver local-first tend to be open source, self-hosted, or the work of individuals who wanted the property for themselves.",
			"The self-hosted home server occupies a strange, honourable position in this story. It is local-first at the household scale: your queue, your files, your feeds, on hardware you can touch, behind a domain you rent for pocket change. It requires exactly the maintenance mindset the industry undervalues, and in exchange it delivers the thing the papers asked for — computing with the ownership semantics of a bookshelf.",
			"What the next decade needs is not a better CRDT. It is boring, durable plumbing for the household server: sync that a family can run, backups that verify themselves, identity that does not route through an ad company. The research is done. What remains is the unglamorous work of making ownership convenient.",
			"Ten years in, local-first is no longer a manifesto. It is a checklist, and the checklist is achievable.",
		},
	},
	{
		ID: "art-005", Title: "A Defence of Marginalia", Byline: "H. Whitmore", Mins: 6,
		Dek: "Writing in books is not vandalism. It is the reader finally holding up their end of the conversation.",
		Paras: []string{
			"There are two kinds of readers: those who keep books pristine, and those whose books look, after one honest reading, like a correspondence. I want to defend the second kind — not as a habit of the sloppy, but as the older and more serious tradition. The pristine book is a book you visited. The marked-up book is a book you answered.",
			"Marginalia is thinking at the exact moment of contact. The note you scrawl beside a paragraph — ‘no’, ‘yes, but’, ‘cf. Brand on shearing layers’ — captures a reaction that will not survive the chapter, let alone the week. Read your own margins a year later and you meet a previous self mid-argument. No summary written afterwards preserves this, because summaries are written by the diplomat who cleans up after the argument.",
			"The physical act matters more than we admit. Underlining is a motor memory; the hand learns the sentence as the eye does. Studies of annotation and recall keep finding the same unsurprising thing: readers who mark remember, not because the ink does anything, but because marking forces a micro-decision — is this worth something? — a thousand times per book. Attention is a muscle that strengthens under exactly this load.",
			"Coleridge's marginalia fill six published volumes; medieval scribes complained about their materials in the margins of scripture; Fermat's greatest provocation was a margin note. The margin has always been where the reader's mind becomes visible. A book with wide margins is an invitation. A book with narrow ones is a lecture.",
			"Digital reading mostly lost this, then slowly began winning it back — first highlights, then notes, now pens on e-ink that feel close enough to paper that the hand forgets. The tools are nearly there. What still lags is the culture: we treat annotation as data to sync rather than as a conversation to reread. The margin note's natural destiny is not a database row. It is being encountered again, in place, by an older you.",
			"Write in your books. They were never finished until you did.",
		},
	},
	{
		ID: "art-006", Title: "The Commonplace Book Returns", Byline: "E. Castellano", Mins: 8,
		Dek: "Four centuries of readers kept quote journals. The PKM movement reinvented them, badly, then well.",
		Paras: []string{
			"Long before anyone said ‘second brain’, readers kept commonplace books: bound notebooks into which they copied passages worth keeping, organised under headings, indexed by hand. Locke published a method for indexing them in 1685. Jefferson kept one. So did Virginia Woolf. The practice lasted four hundred years because it solved a permanent problem — reading is fast, and wisdom is slow.",
			"The crucial feature of the commonplace book is friction. Copying a passage by hand takes a minute per sentence, and that minute is where the value lives: you cannot transcribe a paragraph without deciding, word by word, whether it deserves the labour. The selection pressure is the point. A commonplace book is a record of what survived your own laziness.",
			"Modern capture tools inverted this and called it progress. One tap saves the whole article; the highlight syncs everywhere; the archive grows by gigabytes. And the result is a familiar disappointment — a read-later queue that is really a guilt ledger, ten thousand highlights that no living person will reread. Frictionless capture produces collections with the nutritional value of a screenshot folder.",
			"The correction now underway in note-taking culture is essentially a return to Locke: capture less, revisit more, and make revisiting a scheduled pleasure rather than an aspiration. The tools that work are the ones that push old material back at you — the daily resurfaced quote, the spaced review, the random walk through your own archive. A commonplace book was never a warehouse. It was a garden you walked through.",
			"There is also the matter of the hand. The old practice bound reading to writing physically, and the new e-ink pens make that binding possible again without giving up search and sync. Copy the sentence with a stylus and you have paid the old price and received the old value, plus a backup.",
			"Keep a commonplace book, in whatever medium. But honour the original contract: nothing gets in without costing you something, and everything that gets in comes back to visit.",
		},
		FigAfter: map[int]int{3: 2},
	},
	{
		ID: "art-007", Title: "Attention Is a Practice", Byline: "D. Merrick", Mins: 10,
		Dek: "Against the 'attention as resource' metaphor — you don't spend attention, you train it.",
		Paras: []string{
			"The dominant metaphor says attention is a resource: you have a budget, apps compete to spend it, and the ethical designer merely spends it more respectfully. The metaphor is convenient for everyone — it lets platforms speak of ‘capturing’ attention as if it were rainwater, and lets us speak of being robbed. But it mistakes the nature of the thing. Attention is not a substance you hold. It is a skill you perform.",
			"Watch a birder in a city park. They hear four species in the traffic where you hear traffic. Their attention is not larger than yours; it is trained differently — hundreds of hours of caring about a specific texture of the world have built a perceptual instrument. The same is true of the radiologist reading a scan, the editor hearing a false note in a sentence, the mechanic who can smell a failing clutch. Expertise is mostly attention with a history.",
			"If attention is a practice, then the daily fight with your phone is not about budgeting a resource; it is about what you are rehearsing. An evening of feeds is not spent attention — it is training, involuntary but effective, in a particular skill: rapid appraisal, shallow commitment, constant readiness to switch. You get better at what you do. That is the whole tragedy and the whole hope.",
			"The hope, because practices can be chosen. Thirty minutes of unbroken reading is a training session for a specific and endangered capacity: staying with one argument through its boring middle. The writers who seem superhumanly focused are not gifted with a larger attention budget. They have logged the hours, on purpose, usually with the door shut and the fast machines in another room.",
			"This reframing also changes what we should ask of our tools. The question is not ‘does this app respect my attention?’ but ‘what does this device train me to do?’ A single-purpose reader trains staying. A feed trains leaving. Neither is neutral; there is no neutral. Every interface is a coach, and most of them are coaching you to be worse at the thing you say you want.",
			"Choose your practices the way an athlete chooses exercises — not by what feels effortless, but by what the effort builds. Attention accumulates, in whichever direction you point it.",
		},
	},
	{
		ID: "art-008", Title: "On Rereading", Byline: "P. Nakamura", Mins: 7,
		Dek: "The case for reading fewer books more times — the book doesn't change, but the reader has.",
		Paras: []string{
			"Nabokov insisted that one cannot read a book, only reread it. The first pass through any serious text is spent on logistics — who is speaking, where are we, what happens next. Comprehension of what the book is actually doing begins on the second pass, once suspense stops taxing the reader and the architecture becomes visible. We know this is true of novels. It is more true of ideas.",
			"Yet the whole apparatus of modern reading culture points the other way: the yearly book count, the new-release cycle, the queue that only grows. Rereading feels like standing still while the pile advances. This is an accounting error. The pile measures acquisition; rereading is where the compound interest lives. A book reread at thirty is a different book than it was at twenty, because the instrument reading it has been recalibrated by a decade of living.",
			"There is a practical epistemology here. On first reading, you cannot distinguish the parts that are profound from the parts that are merely unfamiliar. Novelty and insight produce the same tingle. Only on return, when nothing is novel, does the genuinely load-bearing material stand out — and it is rarely what you highlighted the first time. Your old highlights are a record of what surprised you, not of what mattered.",
			"The old highlights are still worth keeping, for a different reason: they are core samples of a previous mind. Rereading with your own marginalia is the closest thing we have to a conversation across time with ourselves — the twenty-year-old's exclamation mark answered by the thirty-year-old's ‘it's more complicated than that’. A well-annotated, twice-read book becomes a palimpsest of selves.",
			"None of this requires abandoning new books. It requires a ratio. One rereading for every handful of first readings is enough to change the character of a reading life — from tourism to residence, from collecting views to knowing a place in all four seasons.",
			"The books that formed you are waiting to find out what you did with it. Go back and report.",
		},
	},
	{
		ID: "art-009", Title: "What the Tides Remember", Byline: "L. Brekke", Mins: 12,
		Dek: "Tide tables are the oldest running prediction system on Earth — and they still beat physics.",
		Paras: []string{
			"Every port on Earth publishes a small daily prophecy: the sea will be here at 06:14, there at 12:41. The tide table is such an ordinary object that we forget what it is — the oldest continuously running prediction system in human use, older than weather forecasting by centuries, and still, in a quiet way, a rebuke to how we think prediction works.",
			"The strange fact about tides is that we predict them without simulating them. The full physics — a rotating, self-gravitating ocean sloshing in irregular basins — is monstrous. The nineteenth-century solution, perfected by Kelvin and Darwin's son George, was to skip the mechanism entirely: decompose the observed record at each port into a sum of harmonic constituents, one per astronomical cycle, and extrapolate. The machine that did it was a brass assembly of gears and pulleys that drew next year's tides with a pen.",
			"Each constituent has a name and a personality. M2, the principal lunar semidiurnal, is the workhorse — the twice-daily heartbeat. S2 follows the sun; K1 and O1 the moon's declination; and the slow ones, with periods of years, remember the orbit's long wobbles. A port's character is its recipe of amplitudes and phases — Bristol's ferocious range and the Baltic's near-tidelessness are the same constituents in different proportions.",
			"There is a lesson here that generalises. The harmonic method works because it respects what is stable — the astronomy — and gives up on what is not — the fluid dynamics of a particular coastline. It models the signal where the signal is periodic and lets the residue be residue. A surprising amount of good forecasting, in any domain, has this shape: find the components that repeat, be humble about the rest.",
			"Climate change is now writing itself into the constituents. Sea-level rise shifts the baseline; dredging and coastal engineering retune basins; some ports' century-old harmonic constants are drifting measurably. The oldest prediction system on Earth has become, inadvertently, one of its longest-baseline sensors. The tables still work. But they are no longer only remembering the moon.",
			"Stand on a harbour wall at slack water and you are watching a computation older than computers reach its answer. The sea checks the table, twice a day, and the table is right.",
		},
		FigAfter: map[int]int{2: 0},
	},
	{
		ID: "art-010", Title: "The Physiology of the Walking Meeting", Byline: "A. Duarte", Mins: 6,
		Dek: "Why legs help thought: what the lab actually knows about walking and cognition.",
		Paras: []string{
			"The anecdotal evidence is ancient and unanimous: Aristotle's school was named for strolling, Dickens logged twenty miles a day, and every writer you admire has a walking habit they describe with suspicious reverence. The lab evidence is younger and more careful, but it points the same direction — something about locomotion changes cognition, and it is worth knowing exactly what.",
			"The Stanford experiments a decade ago gave the effect a number: walking roughly doubled scores on divergent-thinking tests — the free generation of uses, analogies, alternatives — and the effect persisted briefly after sitting back down. Crucially, convergent tasks, the ones with a single correct answer, showed no benefit and sometimes a small cost. Walking is not a general intelligence booster. It is a dial that trades focus for breadth.",
			"The mechanism is only partly settled. Moderate exercise raises cerebral blood flow and arousal without the narrowing that hard exertion causes. Rhythmic, automatic movement appears to occupy just enough executive attention to loosen the mind's grip on its current frame — the same reason showers and dishwashing are idea factories. And walking outdoors adds the attention-restoration effects of natural scenes, a separate and additive phenomenon.",
			"The practical implications are pleasingly specific. Walk for problems that are stuck, not problems that are delicate. Walk early in a project, when the space of options matters more than the correctness of any one of them. Walk without input — the podcast steals exactly the idle channel the effect depends on. And keep a capture tool that works while moving, because the ideas do not schedule themselves for your return.",
			"It is a small, robust, free effect, available several times a day, and most knowledge work is arranged as if it did not exist. The meeting room and the desk are conventions, not requirements. The legs are part of the instrument.",
		},
	},
	{
		ID: "art-011", Title: "Sleep, Memory, and the Night Shift", Byline: "F. Osei", Mins: 9,
		Dek: "Consolidation is not storage — your brain re-edits the day while you sleep, and you can brief the editor.",
		Paras: []string{
			"The folk model says sleep saves your files: the day writes, the night stores. The last two decades of memory research describe something stranger and more useful — the night does not store your experiences, it edits them. Consolidation is an active reconstruction in which some memories are strengthened, most are pruned, and the survivors are rewritten into more abstract, more connected forms.",
			"The hippocampus appears to replay the day at high speed during slow-wave sleep, reactivating patterns in compressed bursts while the neocortex, its long-term partner, listens. What transfers is not the raw recording but the gist — the schema, the rule, the shape of the thing. This is why you can wake up knowing how the new codebase fits together despite going to bed with a head full of disconnected files. The overnight abstraction is real, measured, and repeatable.",
			"The selection step is the practically interesting one. The brain does not consolidate uniformly; it privileges material that was flagged — by emotion, by reward, by expectation of future relevance. In experiments, merely telling subjects they will be tested tomorrow changes what survives the night. The tagging happens at encoding time: what you do in the last waking hours, and what you believe about why it matters, briefs the night editor.",
			"This gives the old advice a mechanism. Reviewing notes before bed is not superstition — it is deliberately raising the salience of the material you want promoted. Sketching tomorrow's problem before sleep genuinely recruits the night shift, which is why the morning so often opens with the answer already half-formed. The commonplace review, the evening walk-through of highlights: these are consolidation practices wearing literary clothes.",
			"The cost side is equally mechanical. Truncated sleep disproportionately cuts late-night REM and second-half slow-wave activity — precisely the phases doing integration work. The all-nighter does not merely make you tired; it cancels the edit. What you keep from a crammed day is the raw footage, unorganised, most of it destined for deletion anyway.",
			"You spend a third of your life in the editing room. The material you hand it at the door is one of the few levers you actually control.",
		},
	},
	{
		ID: "art-012", Title: "Birdsong at the Edge of the City", Byline: "T. Kowalczyk", Mins: 8,
		Dek: "Urban birds are rewriting their songs to be heard over traffic — a live experiment in adaptation.",
		Paras: []string{
			"Stand at a park's edge at dawn, where the trees meet the arterial road, and you can hear evolution negotiating in real time. The great tits on the traffic side sing higher, shorter, faster than their conspecifics two hundred metres into the green. Low-frequency traffic noise masks the bottom of their range, so city males have shifted their songs upward — a change measured now in dozens of cities on four continents.",
			"The adjustment is not free. In several species the lower-pitched songs are the ones females prefer, honest signals of size and condition. The urban male faces a trade: sing low and be preferred but unheard, or sing high and be heard but discounted. Some populations show the compromise splitting in two — different dawn strategies for rush hour and for the quiet hours, a repertoire keyed to the traffic schedule.",
			"Timing has moved as well. City robins increasingly sing at night, not from confusion but from acoustics: the noise floor at 3 a.m. is the countryside's noon. Dawn choruses begin earlier near airports, tracked to flight schedules. Where the acoustic niche is crowded, the day's structure itself becomes negotiable — the birds are time-shifting, exactly the way we do with everything.",
			"What makes this scientifically precious is the speed and the paper trail. Song is culture as well as genetics — learned, transmitted, drifting — so it adapts within generations, and a century of recordings gives us the before. The blackbird archives of mid-century Europe are now baseline data for a natural experiment nobody designed. Few evolutionary processes let you watch and rewind.",
			"There is a temptation to hear the story as elegy, but the fuller reading is stranger: adaptation is happening, visibly, at the seam between the built and living world, and the seam is where the interesting biology now lives. The city is not the absence of nature. It is a new selective regime, and its first fluent speakers are already singing over the traffic.",
			"Learn one urban song well enough to notice its accent, and every commute becomes fieldwork.",
		},
	},
}

// drawFigure renders a procedural placeholder "image" (no assets needed).
func drawFigure(c *image.RGBA, r image.Rectangle, style int) {
	StrokeRect(c, r, 3, 0)
	in := r.Inset(20)
	switch style {
	case 0: // concentric circles + gradient bars
		cx, cy := in.Min.X+in.Dx()/3, in.Min.Y+in.Dy()/2
		for i, rad := 0, 40; i < 4; i, rad = i+1, rad+45 {
			Circle(c, cx, cy, rad, 6, uint8(i*60))
		}
		bx := in.Min.X + in.Dx()*3/5
		bw := (in.Max.X - bx) / 5
		for i := 0; i < 5; i++ {
			g := uint8(255 * i / 5)
			FillRect(c, image.Rect(bx+i*bw, in.Min.Y+20+i*18, bx+i*bw+bw-8, in.Max.Y-20), g)
		}
	case 2: // colour test card (Kaleido panel check)
		cols := []color.RGBA{
			{220, 30, 30, 255},  // red
			{30, 160, 40, 255},  // green
			{40, 60, 220, 255},  // blue
			{230, 190, 20, 255}, // yellow
			{200, 40, 180, 255}, // magenta
			{30, 190, 200, 255}, // cyan
		}
		bw := in.Dx() / len(cols)
		for i, col := range cols {
			FillRGB(c, image.Rect(in.Min.X+i*bw, in.Min.Y, in.Min.X+i*bw+bw-6, in.Min.Y+in.Dy()/2), col)
		}
		// colour circles on the lower half
		cy := in.Min.Y + in.Dy()*3/4
		for i, col := range cols {
			CircleRGB(c, in.Min.X+bw/2+i*bw, cy, 42, 10, col)
		}
	default: // hatched "photo" with horizon
		hy := in.Min.Y + in.Dy()*2/3
		for y := in.Min.Y; y < hy; y += 6 {
			HLine(c, in.Min.X, in.Max.X, y, 1, 160)
		}
		FillRect(c, image.Rect(in.Min.X, hy, in.Max.X, in.Max.Y), 90)
		Circle(c, in.Min.X+in.Dx()*3/4, in.Min.Y+in.Dy()/3, 50, 8, 0)
	}
	DrawStringTop(c, Small, "fig. — placeholder image", r.Min.X+10, r.Max.Y-40, 60)
}
