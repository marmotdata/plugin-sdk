package pluginsdk

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestManagedFromStatusLeavesOtherErrorsAlone(t *testing.T) {
	require.NoError(t, managedFromStatus(nil))
	foreign, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&errdetails.ErrorInfo{Reason: managedReason, Domain: "example.com"})
	require.NoError(t, err)
	for _, err := range []error{errors.New("stale"), status.Error(codes.FailedPrecondition, "stale"), status.Error(codes.Unknown, "stale"), foreign.Err()} {
		assert.Equal(t, err, managedFromStatus(err))
	}
}

func TestManagedFromStatusKeepsARefusalItCannotReadInFull(t *testing.T) {
	st, err := status.New(codes.FailedPrecondition, "managed").WithDetails(&errdetails.ErrorInfo{Reason: managedReason, Domain: managedDomain, Metadata: map[string]string{managedKey: `[{"manager":"argocd"},3]`}})
	require.NoError(t, err)
	var refusal *ManagedError
	require.ErrorAs(t, managedFromStatus(st.Err()), &refusal)
	assert.Equal(t, "managed", refusal.Message)
	assert.Nil(t, refusal.Managed)
	assert.Empty(t, refusal.TargetMRN)
}

func TestManagedErrorSendsATargetMRNOnlyWhenItHasOne(t *testing.T) {
	for _, mrn := range []string{"", "mrn://asset/kubernetes/deployment/payments/api"} {
		sent := &ManagedError{Message: "managed", TargetMRN: mrn}
		details := sent.GRPCStatus().Details()
		require.Len(t, details, 1)
		got, present := details[0].(*errdetails.ErrorInfo).GetMetadata()[managedTargetKey]
		assert.Equal(t, mrn != "", present)
		assert.Equal(t, mrn, got)
		var refusal *ManagedError
		require.ErrorAs(t, managedFromStatus(sent.GRPCStatus().Err()), &refusal)
		assert.Equal(t, mrn, refusal.TargetMRN)
	}
}
