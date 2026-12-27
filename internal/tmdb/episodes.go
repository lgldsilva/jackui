package tmdb

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/httpretry"
	"golang.org/x/sync/errgroup"
)

// Series is a complete list of the show's dated, released regular episodes.
type Series struct {
	ID            int       `json:"id"`
	Title         string    `json:"title"`
	OriginalTitle string    `json:"originalTitle"`
	Year          int       `json:"year,omitempty"`
	Episodes      []Episode `json:"episodes"`
}

type Episode struct {
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	Name    string `json:"name"`
	AirDate string `json:"airDate"`
}

type seasonRef struct {
	Number *int `json:"season_number"`
	Count  *int `json:"episode_count"`
}

type showDetails struct {
	ID            int         `json:"id"`
	Title         string      `json:"name"`
	OriginalTitle string      `json:"original_name"`
	FirstAirDate  string      `json:"first_air_date"`
	Seasons       []seasonRef `json:"seasons"`
}

type seasonDetails struct {
	Number   int `json:"season_number"`
	Episodes []struct {
		Number  int    `json:"episode_number"`
		Season  *int   `json:"season_number"`
		Name    string `json:"name"`
		AirDate string `json:"air_date"`
	} `json:"episodes"`
}

// Limit upstream amplification even for malformed listings. A series can
// span many decades, but never silently truncate a response at these limits.
const (
	maxCatalogSeasons = 200
	parallelSeasons   = 4
	catalogTimeout    = 30 * time.Second
)

var errIncompleteCatalog = errors.New("tmdb: inconsistent series catalog")

// ReleasedEpisodes follows the season numbers TMDB actually lists. Season
// zero contains specials. One date cutoff applies even across local midnight.
func (c *Client) ReleasedEpisodes(ctx context.Context, id int) (*Series, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrDisabled
	}
	if id <= 0 {
		return nil, errors.New("tmdb: invalid series id")
	}
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	today := time.Now().Format(time.DateOnly)
	path := "/tv/" + strconv.Itoa(id)
	var show showDetails
	if err := c.getCatalog(ctx, path, &show); err != nil {
		return nil, err
	}
	if show.ID != id || strings.TrimSpace(show.Title) == "" || show.Seasons == nil {
		return nil, errIncompleteCatalog
	}
	seasons, err := regularSeasons(show.Seasons)
	if err != nil {
		return nil, err
	}
	rows, err := c.episodesBySeason(ctx, path, seasons, today)
	if err != nil {
		return nil, err
	}
	series := &Series{ID: id, Title: show.Title, OriginalTitle: show.OriginalTitle, Episodes: rows}
	if date, err := time.Parse(time.DateOnly, show.FirstAirDate); err == nil {
		series.Year = date.Year()
	}
	return series, nil
}

func regularSeasons(refs []seasonRef) ([]seasonRef, error) {
	list := make([]seasonRef, 0)
	seen := make(map[int]bool)
	for _, ref := range refs {
		if ref.Number == nil || *ref.Number < 0 || seen[*ref.Number] {
			return nil, errIncompleteCatalog
		}
		if *ref.Number == 0 {
			continue
		}
		seen[*ref.Number] = true
		list = append(list, ref)
		if len(list) > maxCatalogSeasons {
			return nil, errIncompleteCatalog
		}
	}
	return list, nil
}

func (c *Client) episodesBySeason(ctx context.Context, path string, seasons []seasonRef, today string) ([]Episode, error) {
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(parallelSeasons)
	batches := make([][]Episode, len(seasons))
	for i, season := range seasons {
		if work.Err() != nil {
			break
		}
		group.Go(func() error {
			var detail seasonDetails
			if err := c.getCatalog(work, path+"/season/"+strconv.Itoa(*season.Number), &detail); err != nil {
				return err
			}
			episodes, err := detail.released(season, today)
			batches[i] = episodes
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows := []Episode{}
	for _, batch := range batches {
		rows = append(rows, batch...)
	}
	slices.SortFunc(rows, func(a, b Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	return rows, nil
}

func (s seasonDetails) released(ref seasonRef, today string) ([]Episode, error) {
	if s.Number != *ref.Number || s.Episodes == nil || (ref.Count != nil && len(s.Episodes) != *ref.Count) {
		return nil, errIncompleteCatalog
	}
	seen := make(map[int]bool)
	var rows []Episode
	for _, ep := range s.Episodes {
		if ep.Number <= 0 || seen[ep.Number] || (ep.Season != nil && *ep.Season != s.Number) {
			return nil, errIncompleteCatalog
		}
		seen[ep.Number] = true
		if !releasedBy(ep.AirDate, today) {
			continue
		}
		rows = append(rows, Episode{Season: s.Number, Episode: ep.Number, Name: ep.Name, AirDate: ep.AirDate})
	}
	return rows, nil
}

func releasedBy(airDate, today string) bool {
	date, err := time.Parse(time.DateOnly, airDate)
	return err == nil && date.Year() > 0 && airDate <= today
}

func (c *Client) getCatalog(ctx context.Context, path string, out any) error {
	return c.getJSON(ctx, path, url.Values{}, out)
}

// getJSON reads a TMDB resource. It owns q, and no error carries the key.
func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	q.Set("api_key", c.apiKey)
	q.Set("language", "pt-BR")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path+"?"+q.Encode(), nil)
	if err != nil {
		return httpretry.RedactURL(err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return httpretry.RedactURL(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tmdb: catalog returned %d", resp.StatusCode)
	}
	return decodeJSON(resp.Body, out)
}
