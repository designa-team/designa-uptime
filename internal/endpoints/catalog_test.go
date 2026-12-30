package endpoints

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func example(slug string) Site {
	return Site{PK: Partition, Slug: slug, Name: "Sitio " + slug, URL: "https://example.com/path?q=a%2Fb", Group: "UPA", Enabled: true, Method: "GET", TimeoutSeconds: 30, MaxAttempts: 3}
}

func TestValidation(t *testing.T) {
	for _, change := range []func(*Site){
		func(s *Site) { s.PK = "foo" }, func(s *Site) { s.Slug = "ups/../a" }, func(s *Site) { s.Name = "" },
		func(s *Site) { s.Group = "\nUPA" }, func(s *Site) { s.Order = -1 }, func(s *Site) { s.Method = "POST" },
		func(s *Site) { s.TimeoutSeconds = 31 }, func(s *Site) { s.MaxAttempts = 4 },
		func(s *Site) { s.MaxAttempts = 0 }, func(s *Site) { s.TimeoutSeconds = 0 },
		func(s *Site) { s.URL = "ftp://example.com" }, func(s *Site) { s.URL = "https://admin:pw@example.com/" },
		func(s *Site) { s.URL = "http://169.254.169.254/latest/" }, func(s *Site) { s.URL = "http://[::1]/" },
		func(s *Site) { s.URL = "https://localhost/a" }, func(s *Site) { s.URL = "https://example.mx:0" },
		func(s *Site) { s.NodeAlias = "server.internal" }, func(s *Site) { s.NodeAlias = "NODO-1"; s.NodeName = "nodo-1" },
	} {
		s := example("ejemplo")
		change(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("se aceptó %+v", s)
		}
	}
}

func TestAliasConsistency(t *testing.T) {
	a, b := example("a"), example("b")
	a.NodeName, a.NodeAlias = "server.internal", "nodo-01"
	b.NodeName, b.NodeAlias = a.NodeName, a.NodeAlias
	if err := Validate([]Site{a, b}); err != nil {
		t.Fatal(err)
	}
	b.NodeName = "other.internal"
	if err := Validate([]Site{a, b}); err == nil {
		t.Fatal("un alias no puede referirse a dos nodos")
	}
	b.NodeName, b.NodeAlias = a.NodeName, "nodo-02"
	if err := Validate([]Site{a, b}); err == nil {
		t.Fatal("un nodo no puede tener dos alias")
	}
	a.NodeName, b.NodeName, b.NodeAlias = "interno", "", "INTERNO"
	if err := Validate([]Site{a, b}); err == nil {
		t.Fatal("se expuso el nombre privado de otro servidor")
	}
}

// Fake DynamoDB pages, one successful write per PutItem and simulated races.
type fakeDDB struct {
	rows          []item
	queries, puts int
	failAt        int
	update        *dynamodb.UpdateItemInput
}

func (db *fakeDDB) Query(_ context.Context, q *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	if !aws.ToBool(q.ConsistentRead) || q.ExpressionAttributeValues[":pk"].(*types.AttributeValueMemberS).Value != "ENDPOINT" {
		return nil, errors.New("expected consistent ENDPOINT query")
	}
	db.queries++
	r := &dynamodb.QueryOutput{}
	if len(db.rows) == 0 {
		return r, nil
	}
	if len(q.ExclusiveStartKey) == 0 && len(db.rows) > 1 {
		r.Items = db.rows[:1]
		r.LastEvaluatedKey = item{"pk": db.rows[0]["pk"], "slug": db.rows[0]["slug"]}
	} else if len(q.ExclusiveStartKey) > 0 {
		r.Items = db.rows[1:]
	} else {
		r.Items = db.rows
	}
	return r, nil
}

func (db *fakeDDB) PutItem(_ context.Context, p *dynamodb.PutItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error) {
	db.puts++
	if db.puts == db.failAt {
		return nil, errors.New("interrupted")
	}
	if aws.ToString(p.ConditionExpression) != "attribute_not_exists(pk)" {
		return nil, errors.New("unguarded put")
	}
	for _, r := range db.rows {
		if reflect.DeepEqual(r["slug"], p.Item["slug"]) {
			return nil, &types.ConditionalCheckFailedException{}
		}
	}
	db.rows = append(db.rows, p.Item)
	return &dynamodb.PutItemOutput{}, nil
}

func (db *fakeDDB) UpdateItem(_ context.Context, u *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	db.update = u
	if db.failAt > 0 {
		return nil, &types.ConditionalCheckFailedException{}
	}
	return &dynamodb.UpdateItemOutput{}, nil
}

func TestSeedResumesPreservingEdits(t *testing.T) {
	ctx := t.Context()
	db := &fakeDDB{failAt: 2}
	cat := &Catalog{db, "sites"}
	a, b, c := example("a"), example("b"), example("c")
	b.Enabled = false
	c.Order = 2
	sites := []Site{c, b, a}
	if n, err := cat.Seed(ctx, sites); n != 1 || err == nil {
		t.Fatalf("expected first write, got %d, %v", n, err)
	}
	db.rows[0]["nodeAlias"] = &types.AttributeValueMemberS{Value: "nodo-04"}
	if n, err := cat.Seed(ctx, sites); n != 2 || err != nil {
		t.Fatalf("seed resume %d, %v", n, err)
	}
	if n, err := cat.Seed(ctx, sites); n != 0 || err != nil {
		t.Fatalf("seed replay %d, %v", n, err)
	}
	db.queries = 0
	actual, err := cat.List(ctx)
	c.NodeAlias = "nodo-04"
	if err != nil || db.queries != 2 || !reflect.DeepEqual(actual, []Site{a, b, c}) {
		t.Fatalf("pagination or sorting: %v, %v", actual, err)
	}
	if err := cat.Add(ctx, a); err == nil {
		t.Fatal("duplicate accepted")
	}
	if n, err := cat.Seed(ctx, []Site{example("ok"), example("!bad")}); err == nil || n != 0 || db.puts != 4 {
		t.Fatalf("invalid batch changed data: %d, %v", n, err)
	}
	db.rows[0]["maxAttempts"] = &types.AttributeValueMemberN{Value: "4"}
	if _, err := cat.List(ctx); err == nil {
		t.Fatal("invalid console edit accepted")
	}
	db.rows[0]["maxAttempts"] = &types.AttributeValueMemberN{Value: "3"}
	delete(db.rows[0], "enabled")
	if _, err := cat.List(ctx); err == nil {
		t.Fatal("missing enabled flag silently disabled the site")
	}
}

func TestConditionalEdit(t *testing.T) {
	ctx := t.Context()
	a := example("a")
	row, err := attributevalue.MarshalMap(a)
	if err != nil {
		t.Fatal(err)
	}
	delete(row, "nodeAlias")
	db := &fakeDDB{rows: []item{row}}
	cat := &Catalog{db, "sites"}
	patch := func(s *Site) error { s.NodeAlias = "nodo-01"; s.Enabled = false; return nil }
	if err = cat.Update(ctx, "a", patch); err != nil {
		t.Fatal(err)
	}
	u := db.update
	cond := aws.ToString(u.ConditionExpression)
	if !strings.Contains(cond, "attribute_not_exists(#nodeAlias)") || !strings.Contains(cond, "#enabled = :oldenabled") ||
		u.ExpressionAttributeValues[":newenabled"].(*types.AttributeValueMemberBOOL).Value ||
		u.ExpressionAttributeValues[":newnodeAlias"].(*types.AttributeValueMemberS).Value != "nodo-01" {
		t.Fatalf("invalid patch %+v", u)
	}
	db.failAt = 1
	if err = cat.Update(ctx, "a", patch); err == nil || !strings.Contains(err.Error(), "cambió") {
		t.Fatal("concurrent edit accepted")
	}
}
