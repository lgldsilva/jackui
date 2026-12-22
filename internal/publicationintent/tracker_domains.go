package publicationintent

import (
	"context"
	"net/url"
	"slices"
	"strings"
)

func trackerDomains(magnet string) []string {
	u, err := url.Parse(magnet)
	if err != nil || u.Scheme != "magnet" {
		return nil
	}
	seen := map[string]bool{}
	var domains []string
	for _, tr := range u.Query()["tr"] {
		announce, err := url.Parse(tr)
		if err != nil {
			continue
		}
		switch announce.Scheme {
		case "http", "https", "udp", "udp4", "udp6":
			host := strings.TrimSuffix(strings.ToLower(announce.Hostname()), ".")
			if host != "" && len(host) <= 253 && !seen[host] && !strings.Contains(host, "%") {
				domains = append(domains, host)
				seen[host] = true
			}
		}
	}
	return domains
}

// RememberTrackers is called after admitting a user's direct publication.
// One insert per torrent, also for packs of thousands of files.
func (s *Store) RememberTrackers(ctx context.Context, owner int64, hash, magnet string) error {
	domains := trackerDomains(magnet)
	if len(domains) == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO publication_tracker_domains(owner_id,info_hash,domain)
 SELECT $1,$2,unnest($3::text[])
 WHERE EXISTS(SELECT 1 FROM publication_intents WHERE owner_id=$1 AND asset_version=$2)
 ON CONFLICT DO NOTHING`, owner, hash, domains)
	return err
}

// TrackerDomains only reads the caller's own publication history. Older
// publications can also match an original download that is still on disk.
func (s *Store) TrackerDomains(ctx context.Context, owner int64, hashes []string) (map[string][]string, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	// Download rows from before hashes were lowered may be in upper case.
	spellings := slices.Clone(hashes)
	for _, h := range hashes {
		spellings = append(spellings, strings.ToUpper(h))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT info_hash,domain,'' FROM publication_tracker_domains
 WHERE owner_id=$1 AND info_hash=ANY($2::text[])
 UNION SELECT lower(info_hash),'',magnet FROM downloads WHERE user_id=$1 AND info_hash=ANY($3::text[]) AND NOT keep_seeding`, owner, hashes, spellings)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]string{}
	for rows.Next() {
		var hash, domain, magnet string
		if err := rows.Scan(&hash, &domain, &magnet); err != nil {
			return nil, err
		}
		if domain != "" {
			result[hash] = append(result[hash], domain)
		} else {
			result[hash] = append(result[hash], trackerDomains(magnet)...)
		}
	}
	return result, rows.Err()
}
