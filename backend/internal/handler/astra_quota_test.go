package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type astraTestSettings struct{ service.SettingRepository }

func (astraTestSettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, nil
}

func TestAstraQuotaProtocol429AndRoleExemption(t *testing.T) {
	for _, tc := range []struct {
		name      string
		role      string
		spent     float64
		anthropic bool
		blocked   bool
	}{
		{"under", service.RoleUser, 499.99, false, false},
		{"full OpenAI", service.RoleUser, 500, false, true},
		{"full Messages", service.RoleUser, 500, true, true},
		{"admin", service.RoleAdmin, 900, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			if tc.role == service.RoleUser {
				mock.ExpectQuery("SELECT COALESCE").WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(tc.spent))
			}
			quota := service.NewAstraQuota(astraTestSettings{}, nil, db)
			h := &OpenAIGatewayHandler{autoModelRouting: service.NewAutoModelRouting(nil, nil, &service.OpenAIGatewayService{}, quota)}
			key := &service.APIKey{UserID: 7, User: &service.User{Role: tc.role}}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			require.Equal(t, tc.blocked, h.rejectAstraQuota(c, key, "GPT-6.2-ASTRA", tc.anthropic, false))
			if tc.blocked {
				require.Equal(t, http.StatusTooManyRequests, rec.Code)
				require.Contains(t, rec.Body.String(), "rate_limit_error")
				require.Contains(t, rec.Body.String(), "$500.00")
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
