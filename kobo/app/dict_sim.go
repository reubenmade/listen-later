//go:build sim

package main

import (
	"fmt"
	"strings"
)

// The simulator's own little dictionary and a canned Wikipedia, so the
// lookup screens are reproducible on any machine (no WordNet file, no
// network). The definitions are written for the sim, not taken from anywhere.

func simDictionary(path string) error {
	sense := func(def string, ex ...string) string {
		s := "<li>" + def
		if len(ex) > 0 {
			s += "<br/><i>“" + strings.Join(ex, "”; “") + "”</i>"
		}
		return s + "</li>"
	}
	pos := func(name string, senses ...string) string {
		return "<p><b>" + name + "</b></p><ol>" + strings.Join(senses, "") + "</ol>"
	}
	var many []string
	for i := 1; i <= 14; i++ {
		many = append(many, sense(fmt.Sprintf("the %s sense of a word with a great many of them, set long enough to wrap onto a second line", ordinal(i)),
			"an example of it in use"))
	}
	return writeDictZip(path, []dictWord{
		{head: "inspect", variants: []string{"inspected"}, body: pos("verb",
			sense("look at something closely to judge its condition or to find what is wrong with it",
				"inspect the roof after a storm", "the mechanic inspected the brakes"),
			sense("visit a place officially to see that the rules are being kept",
				"the school is inspected every year"),
		) + "<p><i>also: examine, check, look over</i></p>"},
		{head: "maintenance", body: pos("noun",
			sense("the work of keeping something in good condition", "the building needs regular maintenance"),
			sense("money paid to support someone"))},
		{head: "discover", body: pos("verb",
			sense("find something out for the first time", "she discovered the cause of the fault"))},
		{head: "dashboard", body: pos("noun",
			sense("a panel of gauges and controls in front of a driver"),
			sense("a screen that brings together the figures that show how something is doing"))},
		{head: "run", variants: []string{"ran"}, body: pos("verb", many...)},
	})
}

func ordinal(i int) string {
	w := []string{"zeroth", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth",
		"ninth", "tenth", "eleventh", "twelfth", "thirteenth", "fourteenth"}
	if i < len(w) {
		return w[i]
	}
	return fmt.Sprint(i, "th")
}

func simWikipedia(q string) (WikiSummary, error) {
	if strings.EqualFold(q, "inspecting") || strings.EqualFold(q, "inspect") {
		return WikiSummary{
			Title:       "Inspection",
			Description: "Careful examination of something against a standard",
			Extract: "An inspection is a close look at a thing (a building, a machine, a piece of work) to decide " +
				"whether it is as it should be. The inspector measures or tests what can be measured, compares it " +
				"with what is required, and records what does not conform.\n" +
				"(The simulator's canned answer: on the device this text comes from Wikipedia.)",
		}, nil
	}
	return WikiSummary{}, errWikiNone
}
