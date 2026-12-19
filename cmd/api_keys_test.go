package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyCleanupHelpMatchesSessionBehavior(t *testing.T) {
	for _, text := range []string{
		apiKeysDeleteCmd.Long,
		apiKeysRotateCmd.Long,
		apiKeysRotateCmd.Flags().Lookup("expire-in-days").Usage,
	} {
		assert.Contains(t, text, "browser sessions")
	}
	assert.Contains(t, apiKeysDeleteCmd.Long, "unsaved profile changes")
	assert.Contains(t, apiKeysDeleteCmd.Long, "key is not deleted")
	assert.Contains(t, apiKeysRotateCmd.Long, "Grace-period and natural expiry do not end")
	assert.Contains(t, apiKeysRotateCmd.Long, "rotation is not completed")
}

type FakeAPIKeysService struct {
	NewFunc    func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error)
	GetFunc    func(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error)
	UpdateFunc func(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error)
	ListFunc   func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error)
	RotateFunc func(ctx context.Context, id string, body kernel.APIKeyRotateParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error)
	DeleteFunc func(ctx context.Context, id string, opts ...option.RequestOption) error
}

func (f *FakeAPIKeysService) New(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, body, opts...)
	}
	return createdAPIKeyFromJSON(`{"id":"key_123","name":"default","key":"sk_test","masked_key":"sk_...test","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
}

func (f *FakeAPIKeysService) Get(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, query, opts...)
	}
	return apiKeyFromJSON(`{"id":"` + id + `","name":"default","masked_key":"sk_...test","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
}

func (f *FakeAPIKeysService) Update(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	name := "default"
	if body.Name.Valid() {
		name = body.Name.Value
	}
	return apiKeyFromJSON(`{"id":"` + id + `","name":"` + name + `","masked_key":"sk_...test","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
}

func (f *FakeAPIKeysService) List(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, query, opts...)
	}
	return &pagination.OffsetPagination[kernel.APIKey]{Items: []kernel.APIKey{}}, nil
}

func (f *FakeAPIKeysService) Rotate(ctx context.Context, id string, body kernel.APIKeyRotateParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
	if f.RotateFunc != nil {
		return f.RotateFunc(ctx, id, body, opts...)
	}
	return createdAPIKeyFromJSON(`{"id":"key_rotated","name":"default","key":"sk_rotated","masked_key":"sk_...ated","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
}

func (f *FakeAPIKeysService) Delete(ctx context.Context, id string, opts ...option.RequestOption) error {
	if f.DeleteFunc != nil {
		return f.DeleteFunc(ctx, id, opts...)
	}
	return nil
}

func createdAPIKeyFromJSON(raw string) *kernel.CreatedAPIKey {
	var key kernel.CreatedAPIKey
	if err := json.Unmarshal([]byte(raw), &key); err != nil {
		panic(err)
	}
	return &key
}

func apiKeyFromJSON(raw string) *kernel.APIKey {
	var key kernel.APIKey
	if err := json.Unmarshal([]byte(raw), &key); err != nil {
		panic(err)
	}
	return &key
}

func TestAPIKeysCreateBuildsParamsAndPrintsPlaintextKey(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		NewFunc: func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			assert.Equal(t, "ci", body.Name)
			assert.True(t, body.DaysToExpire.Valid())
			assert.Equal(t, int64(30), body.DaysToExpire.Value)
			assert.True(t, body.ProjectID.Valid())
			assert.Equal(t, "proj_123", body.ProjectID.Value)
			return createdAPIKeyFromJSON(`{"id":"key_123","name":"ci","key":"sk_live_123","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":"proj_123","project_name":"Prod"}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Create(context.Background(), APIKeysCreateInput{
		Name: "ci",
		DaysToExpire: Int64Flag{
			Set:   true,
			Value: 30,
		},
		ProjectID: "proj_123",
	})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "Created API key: key_123")
	assert.Contains(t, out, "key_123")
	assert.Contains(t, out, "sk_live_123")
	assert.Contains(t, out, "Prod")
}

func TestAPIKeysCreateSupportsExactExpiryAndPolicy(t *testing.T) {
	capturePtermOutput(t)
	expiresAt := "2099-01-15T09:00:00Z"
	fake := &FakeAPIKeysService{
		NewFunc: func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			expectedExpiry, err := time.Parse(time.RFC3339, expiresAt)
			require.NoError(t, err)
			assert.True(t, body.ExpiresAt.Valid())
			assert.Equal(t, expectedExpiry, body.ExpiresAt.Value)
			require.Len(t, body.Policy.Statements, 2)
			assert.Equal(t, "browsers:use", body.Policy.Statements[0].Action)
			assert.Equal(t, "projects/proj_123/browsers/*", body.Policy.Statements[0].Resource)
			assert.Equal(t, "vaults:read", body.Policy.Statements[1].Action)
			return createdAPIKeyFromJSON(`{"id":"key_123","name":"ci","key":"sk_live_123","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123"},"expires_at":"2099-01-15T09:00:00Z","project_id":"proj_123"}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Create(context.Background(), APIKeysCreateInput{
		Name:      "ci",
		ExpiresAt: expiresAt,
		ProjectID: "proj_123",
		Policy:    `{"statements":[{"action":"browsers:use","resource":"projects/proj_123/browsers/*"},{"action":"vaults:read","resource":"projects/proj_123/vaults/*"}]}`,
	})
	require.NoError(t, err)
}

func TestAPIKeysCreateSupportsServiceAccountAndSourceIPCondition(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		NewFunc: func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			require.True(t, body.ServiceAccountID.Valid())
			assert.Equal(t, "sa_123", body.ServiceAccountID.Value)
			require.True(t, body.ProjectID.Valid())
			require.Len(t, body.Policy.Statements, 1)
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"name":"automation","project_id":"proj_123","service_account_id":"sa_123","policy":{"statements":[{"action":"browsers:use","resource":"projects/proj_123/browsers/*","condition":{"key":"source_ip","operator":"in","values":["203.0.113.0/24"]}}]}}`, string(raw))
			return createdAPIKeyFromJSON(`{"id":"key_123","name":"automation","key":"sk_live_123","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123"},"expires_at":null,"project_id":"proj_123","service_account_id":"sa_123"}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Create(context.Background(), APIKeysCreateInput{
		Name:             "automation",
		ProjectID:        "proj_123",
		ServiceAccountID: "sa_123",
		Policy:           `{"statements":[{"action":"browsers:use","resource":"projects/proj_123/browsers/*","condition":{"key":"source_ip","operator":"in","values":["203.0.113.0/24"]}}]}`,
	})
	require.NoError(t, err)
}

func TestAPIKeysCreateServiceAccountRequiresProjectAndPolicy(t *testing.T) {
	c := APIKeysCmd{apiKeys: &FakeAPIKeysService{}}

	err := c.Create(context.Background(), APIKeysCreateInput{Name: "automation", ServiceAccountID: "sa_123"})
	require.ErrorContains(t, err, "--project-id")

	err = c.Create(context.Background(), APIKeysCreateInput{Name: "automation", ServiceAccountID: "sa_123", ProjectID: "proj_123"})
	require.ErrorContains(t, err, "--policy")
}

func TestAPIKeysCreateRejectsInvalidExpiryAndPolicy(t *testing.T) {
	called := false
	fake := &FakeAPIKeysService{NewFunc: func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
		called = true
		return nil, nil
	}}
	c := APIKeysCmd{apiKeys: fake}
	tests := []struct {
		name    string
		input   APIKeysCreateInput
		wantErr string
	}{
		{"both expiry forms", APIKeysCreateInput{Name: "ci", DaysToExpire: Int64Flag{Set: true, Value: 30}, ExpiresAt: "2099-01-15T09:00:00Z"}, "mutually exclusive"},
		{"invalid expiry", APIKeysCreateInput{Name: "ci", ExpiresAt: "tomorrow"}, "RFC3339"},
		{"past expiry", APIKeysCreateInput{Name: "ci", ExpiresAt: "2020-01-01T00:00:00Z"}, "future"},
		{"invalid policy json", APIKeysCreateInput{Name: "ci", Policy: "[]"}, "JSON object"},
		{"empty statements", APIKeysCreateInput{Name: "ci", Policy: `{"statements":[]}`}, "between 1 and 256"},
		{"empty statement field", APIKeysCreateInput{Name: "ci", Policy: `{"statements":[{"action":"","resource":"projects/*"}]}`}, "non-empty action and resource"},
		{"invalid condition key", APIKeysCreateInput{Name: "ci", Policy: `{"statements":[{"action":"browsers:use","resource":"*","condition":{"key":"other","operator":"in","values":["203.0.113.0/24"]}}]}`}, "must be source_ip"},
		{"invalid condition network", APIKeysCreateInput{Name: "ci", Policy: `{"statements":[{"action":"browsers:use","resource":"*","condition":{"key":"source_ip","operator":"in","values":["203.0.113.7/24"]}}]}`}, "canonical"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called = false
			err := c.Create(context.Background(), tt.input)
			require.ErrorContains(t, err, tt.wantErr)
			assert.False(t, called)
		})
	}
}

func TestAPIKeysCreateRejectsInvalidDaysToExpire(t *testing.T) {
	c := APIKeysCmd{apiKeys: &FakeAPIKeysService{}}

	err := c.Create(context.Background(), APIKeysCreateInput{
		Name: "ci",
		DaysToExpire: Int64Flag{
			Set:   true,
			Value: 0,
		},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--days-to-expire must be between 1 and 3650")
}

func TestAPIKeysRejectInvalidOutputBeforeCallingAPI(t *testing.T) {
	fake := &FakeAPIKeysService{
		NewFunc: func(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			t.Fatal("New should not be called")
			return nil, nil
		},
		GetFunc: func(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			t.Fatal("Get should not be called")
			return nil, nil
		},
		UpdateFunc: func(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			t.Fatal("Update should not be called")
			return nil, nil
		},
		ListFunc: func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
			t.Fatal("List should not be called")
			return nil, nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	tests := []struct {
		name string
		run  func() error
	}{
		{
			name: "create",
			run:  func() error { return c.Create(context.Background(), APIKeysCreateInput{Name: "ci", Output: "yaml"}) },
		},
		{
			name: "list",
			run:  func() error { return c.List(context.Background(), APIKeysListInput{Output: "yaml"}) },
		},
		{
			name: "get",
			run:  func() error { return c.Get(context.Background(), APIKeysGetInput{ID: "key_123", Output: "yaml"}) },
		},
		{
			name: "update",
			run: func() error {
				return c.Update(context.Background(), APIKeysUpdateInput{ID: "key_123", Name: "ci", Output: "yaml"})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unsupported --output value")
		})
	}
}

func TestAPIKeysListPassesPaginationAndRendersRows(t *testing.T) {
	buf := capturePtermOutput(t)
	key := *apiKeyFromJSON(`{"id":"key_123","name":"ci","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"last_used_at":"2026-05-28T13:30:00Z","project_id":null,"project_name":null}`)
	fake := &FakeAPIKeysService{
		ListFunc: func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
			assert.True(t, query.Limit.Valid())
			assert.Equal(t, int64(10), query.Limit.Value)
			assert.True(t, query.Offset.Valid())
			assert.Equal(t, int64(20), query.Offset.Value)
			return &pagination.OffsetPagination[kernel.APIKey]{Items: []kernel.APIKey{key}}, nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.List(context.Background(), APIKeysListInput{Limit: 10, Offset: 20})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "key_123")
	assert.Contains(t, out, "ci")
	assert.Contains(t, out, "Never")
	assert.Contains(t, out, "Last Used At")
	assert.Contains(t, out, util.FormatLocal(key.LastUsedAt))
}

func TestAPIKeysListSupportsLastUsedAtSort(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		ListFunc: func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
			assert.Equal(t, kernel.APIKeyListParamsSortByLastUsedAt, query.SortBy)
			return &pagination.OffsetPagination[kernel.APIKey]{Items: []kernel.APIKey{}}, nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.List(context.Background(), APIKeysListInput{SortBy: "last_used_at"})
	require.NoError(t, err)
}

func TestAPIKeysListMapsIdentityFiltersAndExpiredStatus(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		ListFunc: func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
			require.True(t, query.CreatedBy.Valid())
			assert.Equal(t, "user_123", query.CreatedBy.Value)
			require.True(t, query.ProjectID.Valid())
			assert.Equal(t, "org", query.ProjectID.Value)
			require.True(t, query.ServiceAccountID.Valid())
			assert.Equal(t, "sa_123", query.ServiceAccountID.Value)
			assert.Equal(t, kernel.APIKeyListParamsPrincipalTypeServiceAccount, query.PrincipalType)
			assert.Equal(t, kernel.APIKeyListParamsStatusExpired, query.Status)
			return &pagination.OffsetPagination[kernel.APIKey]{Items: []kernel.APIKey{}}, nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.List(context.Background(), APIKeysListInput{
		CreatedBy:        "user_123",
		ProjectID:        "org",
		ServiceAccountID: "sa_123",
		PrincipalType:    "service_account",
		Status:           "expired",
	})
	require.NoError(t, err)
}

func TestAPIKeysListSourceIPRestrictionFilter(t *testing.T) {
	capturePtermOutput(t)
	for _, tt := range []struct {
		name string
		flag BoolFlag
		want string
	}{
		{name: "omitted"},
		{name: "restricted", flag: BoolFlag{Set: true, Value: true}, want: "true"},
		{name: "unrestricted", flag: BoolFlag{Set: true}, want: "false"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := &FakeAPIKeysService{
				ListFunc: func(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error) {
					values, err := query.URLQuery()
					require.NoError(t, err)
					assert.Equal(t, tt.flag.Set, values.Has("source_ip_restricted"))
					assert.Equal(t, tt.want, values.Get("source_ip_restricted"))
					return &pagination.OffsetPagination[kernel.APIKey]{}, nil
				},
			}
			c := APIKeysCmd{apiKeys: fake}
			require.NoError(t, c.List(context.Background(), APIKeysListInput{SourceIPRestricted: tt.flag}))
		})
	}
}

func TestAPIKeysListRejectsUnknownPrincipalType(t *testing.T) {
	c := APIKeysCmd{apiKeys: &FakeAPIKeysService{}}
	err := c.List(context.Background(), APIKeysListInput{PrincipalType: "robot"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "user")
	assert.Contains(t, err.Error(), "service_account")
}

func TestFormatAPIKeyLastUsedAtHandlesUnrecordedUse(t *testing.T) {
	key := apiKeyFromJSON(`{"last_used_at":null}`)
	assert.Equal(t, "-", formatAPIKeyLastUsedAt(*key))
}

func TestAPIKeysUpdateRequiresAChange(t *testing.T) {
	c := APIKeysCmd{apiKeys: &FakeAPIKeysService{}}
	err := c.Update(context.Background(), APIKeysUpdateInput{ID: "key_123"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of --name, --policy, or --source-networks")
}

func TestAPIKeysUpdateSourceNetworks(t *testing.T) {
	capturePtermOutput(t)
	for _, tt := range []struct {
		name string
		in   APIKeysUpdateInput
		want string
	}{
		{"unchanged", APIKeysUpdateInput{Name: "renamed"}, `{"name":"renamed"}`},
		{"replace", APIKeysUpdateInput{SourceNetworks: []string{"203.0.113.0/24", "2001:db8::/32"}}, `{"source_networks":["203.0.113.0/24","2001:db8::/32"]}`},
		{"clear", APIKeysUpdateInput{SourceNetworks: []string{}}, `{"source_networks":[]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := &FakeAPIKeysService{
				UpdateFunc: func(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
					raw, err := json.Marshal(body)
					require.NoError(t, err)
					assert.JSONEq(t, tt.want, string(raw))
					return &kernel.APIKey{ID: id}, nil
				},
			}
			tt.in.ID = "key_123"
			c := APIKeysCmd{apiKeys: fake}
			require.NoError(t, c.Update(context.Background(), tt.in))
		})
	}
}

func TestAPIKeysGetShowsSourceNetworks(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		GetFunc: func(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			return apiKeyFromJSON(`{"id":"key_123","source_networks":["203.0.113.7/32"]}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}
	require.NoError(t, c.Get(context.Background(), APIKeysGetInput{ID: "key_123"}))
	assert.Contains(t, buf.String(), "Source Networks")
	assert.Contains(t, buf.String(), "203.0.113.7/32")
}

func TestAPIKeysUpdateCanReplacePolicyWithoutRenaming(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			assert.False(t, body.Name.Valid())
			require.Len(t, body.Policy.Statements, 1)
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"condition":{"key":"source_ip","operator":"in","values":["2001:db8::/32"]}`)
			return apiKeyFromJSON(`{"id":"key_123","name":"ci","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123"},"expires_at":null,"project_id":null,"project_name":null}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Update(context.Background(), APIKeysUpdateInput{
		ID:     "key_123",
		Policy: `{"statements":[{"action":"vaults:read","resource":"projects/proj_123/vaults/*","condition":{"key":"source_ip","operator":"in","values":["2001:db8::/32"]}}]}`,
	})
	require.NoError(t, err)
}

func TestAPIKeysUpdatePrintsTerseSuccess(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAPIKeysService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			assert.Equal(t, "key_123", id)
			require.True(t, body.Name.Valid())
			assert.Equal(t, "renamed", body.Name.Value)
			return apiKeyFromJSON(`{"id":"key_123","name":"renamed","masked_key":"sk_...123","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Update(context.Background(), APIKeysUpdateInput{ID: "key_123", Name: "renamed"})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "Updated API key: key_123")
	assert.NotContains(t, out, "Masked Key")
	assert.NotContains(t, out, "sk_...123")
}

func TestAPIKeysDeleteSkipsConfirmation(t *testing.T) {
	buf := capturePtermOutput(t)
	deleted := false
	fake := &FakeAPIKeysService{
		DeleteFunc: func(ctx context.Context, id string, opts ...option.RequestOption) error {
			assert.Equal(t, "key_123", id)
			deleted = true
			return nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Delete(context.Background(), APIKeysDeleteInput{ID: "key_123", SkipConfirm: true})
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.Contains(t, buf.String(), "Deleted API key: key_123")
}

func TestAPIKeysDeleteReturnsNotFoundError(t *testing.T) {
	fake := &FakeAPIKeysService{
		DeleteFunc: func(ctx context.Context, id string, opts ...option.RequestOption) error {
			assert.Equal(t, "missing_key", id)
			return &kernel.Error{StatusCode: http.StatusNotFound}
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Delete(context.Background(), APIKeysDeleteInput{ID: "missing_key", SkipConfirm: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `API key "missing_key" not found`)
}

func TestAPIKeysDeleteReturnsAPIError(t *testing.T) {
	fake := &FakeAPIKeysService{
		DeleteFunc: func(ctx context.Context, id string, opts ...option.RequestOption) error {
			return errors.New("API error")
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Delete(context.Background(), APIKeysDeleteInput{ID: "key_123", SkipConfirm: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "API error")
}

func TestAPIKeysRotateBuildsParamsAndPrintsNewKey(t *testing.T) {
	buf := capturePtermOutput(t)
	var capturedID string
	var captured kernel.APIKeyRotateParams
	fake := &FakeAPIKeysService{
		RotateFunc: func(ctx context.Context, id string, body kernel.APIKeyRotateParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			capturedID = id
			captured = body
			return createdAPIKeyFromJSON(`{"id":"key_new","name":"ci","key":"sk_new","masked_key":"sk_...new","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	err := c.Rotate(context.Background(), APIKeysRotateInput{
		ID:           "key_123",
		DaysToExpire: Int64Flag{Set: true, Value: 30},
		ExpireInDays: Int64Flag{Set: true, Value: 0},
		SkipConfirm:  true,
	})
	require.NoError(t, err)

	assert.Equal(t, "key_123", capturedID)
	assert.True(t, captured.DaysToExpire.Valid())
	assert.Equal(t, int64(30), captured.DaysToExpire.Value)
	// 0 must reach the API as an explicit value, not be dropped: it expires
	// the rotated key and asynchronously ends its browser sessions rather than
	// using the default grace period.
	assert.True(t, captured.ExpireInDays.Valid())
	assert.Equal(t, int64(0), captured.ExpireInDays.Value)

	out := buf.String()
	assert.Contains(t, out, "Rotated API key key_123 into new key: key_new")
	assert.Contains(t, out, "sk_new")
}

func TestAPIKeysRotateRejectsOutOfRangeDaysToExpire(t *testing.T) {
	c := APIKeysCmd{apiKeys: &FakeAPIKeysService{}}
	err := c.Rotate(context.Background(), APIKeysRotateInput{
		ID:           "key_123",
		DaysToExpire: Int64Flag{Set: true, Value: 4000},
		SkipConfirm:  true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--days-to-expire must be between 1 and 3650")
}

func TestAPIKeysRotateOmitsUnsetParams(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.APIKeyRotateParams
	fake := &FakeAPIKeysService{
		RotateFunc: func(ctx context.Context, id string, body kernel.APIKeyRotateParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error) {
			captured = body
			return createdAPIKeyFromJSON(`{"id":"key_new","name":"ci","key":"sk_new","masked_key":"sk_...new","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"project_id":null,"project_name":null}`), nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	require.NoError(t, c.Rotate(context.Background(), APIKeysRotateInput{ID: "key_123", SkipConfirm: true}))
	assert.False(t, captured.DaysToExpire.Valid())
	assert.False(t, captured.ExpireInDays.Valid())
}

func TestAPIKeysGetPassesIncludeDeleted(t *testing.T) {
	buf := capturePtermOutput(t)
	key := apiKeyFromJSON(`{"id":"key_123","name":"default","masked_key":"sk_...test","created_at":"2026-05-27T12:00:00Z","created_by":{"id":"user_123","email":"dev@example.com","name":"Dev"},"expires_at":null,"last_used_at":"2026-05-28T13:30:00Z","project_id":null,"project_name":null}`)
	var captured kernel.APIKeyGetParams
	fake := &FakeAPIKeysService{
		GetFunc: func(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error) {
			captured = query
			return key, nil
		},
	}
	c := APIKeysCmd{apiKeys: fake}

	require.NoError(t, c.Get(context.Background(), APIKeysGetInput{ID: "key_123", IncludeDeleted: true}))
	assert.True(t, captured.IncludeDeleted.Valid())
	assert.True(t, captured.IncludeDeleted.Value)
	assert.Contains(t, buf.String(), "Last Used At")
	assert.Contains(t, buf.String(), util.FormatLocal(key.LastUsedAt))
}
