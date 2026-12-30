package endpoints

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type database interface {
	dynamodb.QueryAPIClient
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
}

type Catalog struct {
	db    database
	table string
}

func New(client *dynamodb.Client, table string) *Catalog {
	return &Catalog{db: client, table: table}
}

type item = map[string]types.AttributeValue

// Query returns the entire ENDPOINT partition, paginated even though the
// initial catalog fits in a single read. Keep raw values for conditional edits.
func (c *Catalog) query(ctx context.Context) ([]Site, []item, error) {
	pages := dynamodb.NewQueryPaginator(c.db, &dynamodb.QueryInput{
		TableName: aws.String(c.table), ConsistentRead: aws.Bool(true),
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: item{":pk": &types.AttributeValueMemberS{Value: Partition}},
	})
	var rows []item
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, page.Items...)
	}
	var sites []Site
	err := attributevalue.UnmarshalListOfMaps(rows, &sites)
	return sites, rows, err
}

func (c *Catalog) List(ctx context.Context) ([]Site, error) {
	sites, rows, err := c.query(ctx)
	if err != nil {
		return nil, err
	}
	// A missing flag on a manually edited row must not silently disable it.
	for i, row := range rows {
		if _, ok := row["enabled"].(*types.AttributeValueMemberBOOL); !ok {
			return nil, fmt.Errorf("sitio %q: enabled debe ser un booleano", sites[i].Slug)
		}
	}
	if err = Validate(sites); err != nil {
		return nil, err
	}
	sortSites(sites)
	return sites, nil
}

func (c *Catalog) insert(ctx context.Context, s Site) error {
	row, err := attributevalue.MarshalMap(s)
	if err != nil {
		return err
	}
	_, err = c.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(c.table), Item: row,
		ConditionExpression: aws.String("attribute_not_exists(pk)"),
	})
	return err
}

func (c *Catalog) Add(ctx context.Context, s Site) error {
	sites, err := c.List(ctx)
	if err != nil {
		return err
	}
	if err = Validate(append(sites, s)); err != nil {
		return err
	}
	return c.insert(ctx, s)
}

// Seed never replaces existing rows. Retries after partial failure add only
// missing sites, preserving changes made by operators in the meantime.
func (c *Catalog) Seed(ctx context.Context, seed []Site) (int, error) {
	if err := Validate(seed); err != nil {
		return 0, err
	}
	existing, err := c.List(ctx)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	for _, s := range existing {
		known[s.Slug] = true
	}
	var pending []Site
	for _, s := range seed {
		if !known[s.Slug] {
			pending = append(pending, s)
		}
	}
	if err = Validate(append(existing, pending...)); err != nil {
		return 0, err
	}
	n := 0
	for _, s := range pending {
		if err = c.insert(ctx, s); err != nil {
			var collision *types.ConditionalCheckFailedException
			if errors.As(err, &collision) {
				continue
			}
			return n, fmt.Errorf("no se pudo importar %q: %w", s.Slug, err)
		}
		n++
	}
	return n, nil
}

// Update compares all catalog fields with their previous values because a
// console edit may not update a revision counter. Unrelated attributes survive.
func (c *Catalog) Update(ctx context.Context, slug string, edit func(*Site) error) error {
	sites, rows, err := c.query(ctx)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(sites, func(s Site) bool { return s.Slug == slug })
	if index < 0 {
		return fmt.Errorf("sitio %q inexistente", slug)
	}
	s := &sites[index]
	before := *s
	if err = edit(s); err != nil {
		return err
	}
	if s.Slug != slug {
		return fmt.Errorf("no se puede cambiar el slug")
	}
	if err = Validate(sites); err != nil {
		return err
	}
	if *s == before {
		return nil
	}

	next, err := attributevalue.MarshalMap(s)
	if err != nil {
		return err
	}
	attrs := map[string]string{}
	values := item{}
	conditions := []string{"attribute_exists(pk)"}
	var updates []string
	for _, k := range slices.Sorted(maps.Keys(next)) {
		if k == "pk" || k == "slug" {
			continue
		}
		attrs["#"+k] = k
		values[":new"+k] = next[k]
		updates = append(updates, "#"+k+" = :new"+k)
		if prev, ok := rows[index][k]; ok {
			values[":old"+k] = prev
			conditions = append(conditions, "#"+k+" = :old"+k)
		} else {
			conditions = append(conditions, "attribute_not_exists(#"+k+")")
		}
	}
	_, err = c.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                aws.String(c.table),
		Key:                      item{"pk": next["pk"], "slug": next["slug"]},
		ExpressionAttributeNames: attrs, ExpressionAttributeValues: values,
		ConditionExpression: aws.String(strings.Join(conditions, " AND ")),
		UpdateExpression:    aws.String("SET " + strings.Join(updates, ", ")),
	})
	var conflict *types.ConditionalCheckFailedException
	if errors.As(err, &conflict) {
		return fmt.Errorf("el sitio %q cambió durante la edición, comprueba sus datos y reintenta", slug)
	}
	return err
}
