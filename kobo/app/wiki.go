package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Wikipedia from the lookup card: the search API resolves the word or phrase
// to an article title, then the REST summary gives its title, one-line
// description and lead extract. Plain text only; nothing is cached.

// WikiSummary is what the card shows.
type WikiSummary struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Extract     string `json:"extract"`
}

// errWikiNone: Wikipedia has no article for the query.
var errWikiNone = fmt.Errorf("no article")

// wikiFetch blocks on the network (call it off the UI thread). A variable so
// the sim and the tests can answer without a network.
var wikiFetch = fetchWikipedia

const wikiUA = "reubenOS-reader/1.0" // generic: nothing about the owner

var wikiBase = "https://en.wikipedia.org" // a test server in the tests

func fetchWikipedia(q string) (WikiSummary, error) {
	var found struct {
		Pages []struct {
			Key   string `json:"key"`
			Title string `json:"title"`
		} `json:"pages"`
	}
	if err := wikiGet(wikiBase+"/w/rest.php/v1/search/page?limit=1&q="+url.QueryEscape(q), &found); err != nil {
		return WikiSummary{}, err
	}
	if len(found.Pages) == 0 || found.Pages[0].Key == "" {
		return WikiSummary{}, errWikiNone
	}
	var s WikiSummary
	if err := wikiGet(wikiBase+"/api/rest_v1/page/summary/"+url.PathEscape(found.Pages[0].Key), &s); err != nil {
		return WikiSummary{}, err
	}
	s.Extract = strings.TrimSpace(s.Extract)
	if s.Title == "" {
		s.Title = found.Pages[0].Title
	}
	return s, nil
}

func wikiGet(u string, out any) error {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", wikiUA)
	req.Header.Set("Accept", "application/json")
	// the sync client: same timeouts, and the embedded CA roots (sync.go)
	resp, err := syncClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return errWikiNone
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Wikipedia answered HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
