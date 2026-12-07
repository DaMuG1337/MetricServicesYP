package handler

import (
	"context"

	"github.com/DaMuG1337/MetricServices/internal/models"
)

type Storage interface {
	SetGauge(name string, value float64) error
	GetGauge(name string) (float64, bool)
	GetAllGauges() map[string]float64

	SetCounter(name string, value int64) error
	AddCounter(name string, value int64) error
	GetCounter(name string) (int64, bool)

	GetAllCounters() map[string]int64
	GetAllMetrics() []models.Metrics

	UpdateMetrics(ctx context.Context, metrics []models.Metrics) error
}
