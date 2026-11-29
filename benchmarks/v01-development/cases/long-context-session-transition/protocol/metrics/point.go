package metrics

type Point struct {
	Name  string
	Value float64
	Tags  map[string]string
}
