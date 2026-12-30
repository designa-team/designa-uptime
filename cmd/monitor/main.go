package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/designa-team/designa-uptime/internal/alerts"
	"github.com/designa-team/designa-uptime/internal/checker"
	"github.com/designa-team/designa-uptime/internal/endpoints"
	"github.com/designa-team/designa-uptime/internal/monitor"
	"github.com/designa-team/designa-uptime/internal/storage"
)

type Event struct {
	ScheduledTime time.Time `json:"scheduledTime"`
}

func main() {
	cfg, err := config.LoadDefaultConfig(context.Background(), config.WithRetryMaxAttempts(3))
	if err != nil {
		log.Fatal("AWS configuration unavailable")
	}
	engine := monitor.Engine{
		Catalog: endpoints.New(dynamodb.NewFromConfig(cfg), os.Getenv("TABLE_NAME")),
		Checker: checker.New(),
		Store:   storage.S3{Client: s3.NewFromConfig(cfg), StateBucket: os.Getenv("STATE_BUCKET"), SiteBucket: os.Getenv("SITE_BUCKET")},
		Mode:    os.Getenv("MODE"),
	}
	params := ssm.NewFromConfig(cfg)
	lambda.Start(func(ctx context.Context, e Event) error {
		start := time.Now()
		if e.ScheduledTime.IsZero() || e.ScheduledTime.After(start.Add(time.Minute)) {
			return errors.New("invalid scheduledTime")
		}
		if start.Sub(e.ScheduledTime) >= 5*time.Minute {
			return nil
		}
		run := engine
		run.Alerts = alerts.New(params)
		err := run.Run(ctx, e.ScheduledTime)
		log.Printf("round=%s mode=%s elapsedMs=%d completed=%t", e.ScheduledTime.UTC().Format(time.RFC3339), run.Mode, time.Since(start).Milliseconds(), err == nil)
		return err
	})
}
