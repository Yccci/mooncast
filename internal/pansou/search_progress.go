package pansou

import "context"

type SearchProgress struct {
	Stage string `json:"stage"`
	Total int `json:"total"`
	Checked int `json:"checked"`
	Valid int `json:"valid"`
	Invalid int `json:"invalid"`
}

type progressKey struct{}

func WithSearchProgress(ctx context.Context, report func(SearchProgress)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

func reportSearchProgress(ctx context.Context, p SearchProgress) {
	if report, ok := ctx.Value(progressKey{}).(func(SearchProgress)); ok && report != nil && ctx.Err() == nil {
		report(p)
	}
}
