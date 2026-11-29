package routing

import "fmt"

func Select(routes []Route, tenant, region string) (Route, error) {
	for _, route := range routes {
		if route.Enabled {
			return route, nil
		}
	}
	return Route{}, fmt.Errorf("no route")
}
