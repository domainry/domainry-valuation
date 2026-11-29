package redirectsafe

import (
	"fmt"
	"net/url"
	"strings"
)

func Resolve(base, target string) (*url.URL, error) {
	baseURL, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	resolved, err := baseURL.Parse(target)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(resolved.Hostname(), baseURL.Hostname()) {
		return nil, fmt.Errorf("different origin")
	}
	return resolved, nil
}
