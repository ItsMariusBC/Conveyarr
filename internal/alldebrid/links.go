package alldebrid

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Link unlocks a file just before download. Preparation can outlast the
// engine's deadline, so the next attempt resumes with the same delayed ID.
func (c *Client) Link(ctx context.Context, file string) (string, error) {
	var result struct {
		Link    string `json:"link"`
		Delayed int64  `json:"delayed"`
		Status  int    `json:"status"`
	}
	if id, ok := c.account.delayed.LoadAndDelete(file); ok {
		result.Delayed = id.(int64)
	} else if err := c.post(ctx, "/v4/link/unlock", url.Values{"link": {file}}, &result); err != nil {
		return "", err
	}
	if id := result.Delayed; id > 0 {
		for {
			select {
			case <-ctx.Done():
				c.account.delayed.Store(file, id)
				return "", ctx.Err()
			case <-time.After(5 * time.Second):
			}
			result.Link, result.Status = "", 0
			if err := c.post(ctx, "/v4/link/delayed", url.Values{"id": {strconv.FormatInt(id, 10)}}, &result); err != nil {
				if ctx.Err() != nil {
					c.account.delayed.Store(file, id)
				}
				return "", err
			}
			if result.Status == 1 {
				continue
			}
			if result.Status != 2 {
				return "", errors.New("AllDebrid n'a pas pu préparer le lien")
			}
			break
		}
	}
	u, err := url.Parse(result.Link)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || strings.Contains(result.Link, c.key) {
		return "", errors.New("lien AllDebrid invalide")
	}
	return result.Link, nil
}
