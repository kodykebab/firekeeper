package controller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

const (
	actorController = "controller"
	recheckInterval = 60 * time.Second
)

var (
	errDenied   = errors.New("this device does not have the right to do this")
	errInternal = errors.New("internal error, see the log of the controller")
	errUnknown  = errors.New("the controller does not know this key")
	errPending  = errors.New("an admin must approve this key first")
)

// rule says who may call a procedure.
type rule struct {
	role store.Role
	// scoped means that the handler checks the node or the stack itself with caller.require.
	scoped bool
	// open means that the handler identifies the caller itself.
	open bool
}

// A procedure without a rule is denied.
var rules = map[string]rule{
	pbconnect.AgentServiceEnrollProcedure:        {open: true},
	pbconnect.AgentServiceSessionProcedure:       {open: true},
	pbconnect.AgentServiceSendStreamProcedure:    {open: true},
	pbconnect.AgentServiceFetchSnapshotProcedure: {open: true},
	pbconnect.AgentServiceBuildProcedure:         {open: true},

	remote.PrometheusPath: {role: store.RoleViewer},

	pbconnect.IdentityServiceEnrollDeviceProcedure: {open: true},
	pbconnect.IdentityServiceWhoAmIProcedure:       {role: store.RoleViewer, scoped: true},
	pbconnect.IdentityServiceInviteDeviceProcedure: {role: store.RoleAdmin},
	pbconnect.IdentityServiceApproveProcedure:      {role: store.RoleAdmin},
	pbconnect.IdentityServiceRevokeProcedure:       {role: store.RoleAdmin},
	pbconnect.IdentityServiceListProcedure:         {role: store.RoleAdmin},
	pbconnect.IdentityServiceGrantProcedure:        {role: store.RoleAdmin},
	pbconnect.IdentityServiceRevokeGrantProcedure:  {role: store.RoleAdmin},

	pbconnect.TailnetServiceGetProcedure:        {role: store.RoleAdmin},
	pbconnect.TailnetServiceConnectProcedure:    {role: store.RoleAdmin},
	pbconnect.TailnetServiceDisconnectProcedure: {role: store.RoleAdmin},

	pbconnect.CloudflareServiceGetProcedure:        {role: store.RoleAdmin},
	pbconnect.CloudflareServiceConnectProcedure:    {role: store.RoleAdmin},
	pbconnect.CloudflareServiceDisconnectProcedure: {role: store.RoleAdmin},

	pbconnect.GitHubServiceGetProcedure:               {role: store.RoleAdmin},
	pbconnect.GitHubServiceConnectProcedure:           {role: store.RoleAdmin},
	pbconnect.GitHubServiceDisconnectProcedure:        {role: store.RoleAdmin},
	pbconnect.GitHubServiceSetCommitStatusesProcedure: {role: store.RoleAdmin},
	pbconnect.GitHubServiceInspectProcedure:           {role: store.RoleAdmin}, // the token can read more than the caller

	pbconnect.ChannelServiceListChannelsProcedure:  {role: store.RoleAdmin},
	pbconnect.ChannelServiceFilterChannelProcedure: {role: store.RoleAdmin},
	pbconnect.ChannelServiceSetChannelProcedure:    {role: store.RoleAdmin},
	pbconnect.ChannelServiceRemoveChannelProcedure: {role: store.RoleAdmin},

	pbconnect.BackupServiceListBackupsProcedure:        {role: store.RoleViewer, scoped: true},
	pbconnect.BackupServiceStartBackupProcedure:        {role: store.RoleOperator, scoped: true},
	pbconnect.BackupServiceCheckBackupProcedure:        {role: store.RoleOperator, scoped: true},
	pbconnect.BackupServiceRestoreBackupProcedure:      {role: store.RoleAdmin, scoped: true},
	pbconnect.BackupServiceExtractBackupProcedure:      {role: store.RoleAdmin, scoped: true},
	pbconnect.BackupServiceListBackupFilesProcedure:    {role: store.RoleAdmin, scoped: true},
	pbconnect.BackupServiceDownloadBackupFileProcedure: {role: store.RoleAdmin, scoped: true},
	pbconnect.BackupServiceDiscardReplacedProcedure:    {role: store.RoleAdmin, scoped: true},
	pbconnect.BackupServiceListBackupTargetsProcedure:  {role: store.RoleAdmin},
	pbconnect.BackupServiceSetBackupTargetProcedure:    {role: store.RoleAdmin},
	pbconnect.BackupServiceRemoveBackupTargetProcedure: {role: store.RoleAdmin},

	pbconnect.SecretServiceSetProcedure:    {role: store.RoleAdmin},
	pbconnect.SecretServiceListProcedure:   {role: store.RoleAdmin},
	pbconnect.SecretServiceRemoveProcedure: {role: store.RoleAdmin},

	pbconnect.NodeServiceTakeSnapshotProcedure:   {role: store.RoleAdmin},
	pbconnect.NodeServiceInviteProcedure:         {role: store.RoleAdmin},
	pbconnect.NodeServiceApproveProcedure:        {role: store.RoleAdmin},
	pbconnect.NodeServiceRemoveProcedure:         {role: store.RoleAdmin},
	pbconnect.NodeServiceFinishDrainProcedure:    {role: store.RoleAdmin},
	pbconnect.NodeServiceSetHoldProcedure:        {role: store.RoleAdmin},
	pbconnect.NodeServiceSetBuildLimitsProcedure: {role: store.RoleAdmin},
	pbconnect.NodeServiceSetHostSleepProcedure:   {role: store.RoleAdmin},
	pbconnect.NodeServiceTestWakeProcedure:       {role: store.RoleAdmin},
	pbconnect.NodeServiceWakeHostProcedure:       {role: store.RoleOperator},
	pbconnect.NodeServiceRecoverProcedure:        {role: store.RoleAdmin},
	pbconnect.NodeServiceGetProcedure:            {role: store.RoleViewer, scoped: true},
	pbconnect.NodeServiceListProcedure:           {role: store.RoleViewer, scoped: true},

	pbconnect.StackServicePlanProcedure:            {role: store.RoleViewer, scoped: true},
	pbconnect.StackServiceApplyProcedure:           {role: store.RoleAdmin, scoped: true},
	pbconnect.StackServiceRemoveProcedure:          {role: store.RoleAdmin, scoped: true},
	pbconnect.StackServiceGetProcedure:             {role: store.RoleViewer, scoped: true},
	pbconnect.StackServiceListProcedure:            {role: store.RoleViewer, scoped: true},
	pbconnect.StackServiceExportProcedure:          {role: store.RoleViewer, scoped: true},
	pbconnect.StackServiceDraftImportProcedure:     {role: store.RoleViewer, scoped: true},
	pbconnect.StackServicePlanMoveProcedure:        {role: store.RoleAdmin, scoped: true},
	pbconnect.StackServiceStartMoveProcedure:       {role: store.RoleAdmin, scoped: true},
	pbconnect.StackServicePlanConversionProcedure:  {role: store.RoleAdmin}, // they save secrets, as SecretService.Set does
	pbconnect.StackServiceStartConversionProcedure: {role: store.RoleAdmin},
	pbconnect.StackServiceUndoConversionProcedure:  {role: store.RoleAdmin},
	pbconnect.CatalogServiceListProcedure:          {role: store.RoleViewer, scoped: true},
	pbconnect.CatalogServiceListUpdatesProcedure:   {role: store.RoleViewer, scoped: true},
	pbconnect.CatalogServiceCheckImageProcedure:    {role: store.RoleAdmin, scoped: true},
	pbconnect.CatalogServiceCancelUpdateProcedure:  {role: store.RoleAdmin, scoped: true},
	pbconnect.CatalogServiceStartUpdateProcedure:   {role: store.RoleAdmin, scoped: true},
	pbconnect.CatalogServiceDraftProcedure:         {role: store.RoleAdmin, scoped: true},
	pbconnect.CatalogServiceListCatalogsProcedure:  {role: store.RoleAdmin},
	pbconnect.CatalogServiceSetCatalogProcedure:    {role: store.RoleAdmin},
	pbconnect.CatalogServiceRemoveCatalogProcedure: {role: store.RoleAdmin},

	pbconnect.WorkloadServiceGetProcedure:       {role: store.RoleViewer, scoped: true},
	pbconnect.WorkloadServiceListProcedure:      {role: store.RoleViewer, scoped: true},
	pbconnect.WorkloadServiceStartProcedure:     {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceStopProcedure:      {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceRestartProcedure:   {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceRunProcedure:       {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceKeepAwakeProcedure: {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceRetryProcedure:     {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceResolveProcedure:   {role: store.RoleAdmin, scoped: true},

	pbconnect.WorkloadServiceStreamLogsProcedure:     {role: store.RoleOperator, scoped: true},
	pbconnect.WorkloadServiceListVariablesProcedure:  {role: store.RoleViewer, scoped: true},
	pbconnect.WorkloadServiceSetVariablesProcedure:   {role: store.RoleAdmin, scoped: true},
	pbconnect.WorkloadServiceDraftVariablesProcedure: {role: store.RoleViewer, scoped: true},

	pbconnect.DeployServiceDeployProcedure:          {role: store.RoleAdmin, scoped: true},
	pbconnect.DeployServiceRollbackProcedure:        {role: store.RoleOperator, scoped: true},
	pbconnect.DeployServiceListProcedure:            {role: store.RoleViewer, scoped: true},
	pbconnect.DeployServiceBuildCommitProcedure:     {role: store.RoleOperator, scoped: true},
	pbconnect.DeployServiceStopDeployProcedure:      {role: store.RoleOperator, scoped: true},
	pbconnect.DeployServiceStreamDeployLogProcedure: {role: store.RoleOperator, scoped: true},

	pbconnect.AccessServiceCreateTicketProcedure:          {role: store.RoleOperator, scoped: true},
	pbconnect.AccessServiceGetShellsAllowedProcedure:      {role: store.RoleAdmin},
	pbconnect.AccessServiceAllowShellsProcedure:           {role: store.RoleAdmin},
	pbconnect.DiscoveryServiceListProcedure:               {role: store.RoleViewer, scoped: true},
	pbconnect.DiscoveryServiceObserveProcedure:            {role: store.RoleAdmin, scoped: true},
	pbconnect.DiscoveryServiceUnobserveProcedure:          {role: store.RoleAdmin, scoped: true},
	pbconnect.DiscoveryServiceDraftTakeoverProcedure:      {role: store.RoleAdmin, scoped: true},
	pbconnect.MetricsServiceQueryProcedure:                {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceListIdleProcedure:             {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceReviewInsightProcedure:        {role: store.RoleAdmin, scoped: true},
	pbconnect.MetricsServiceStartRebalanceStepProcedure:   {role: store.RoleAdmin},
	pbconnect.MetricsServicePlanDrainProcedure:            {role: store.RoleAdmin},
	pbconnect.MetricsServicePlanRebalanceProcedure:        {role: store.RoleAdmin},
	pbconnect.MetricsServiceSetPlacementProcedure:         {role: store.RoleAdmin},
	pbconnect.MetricsServiceListTopologyProcedure:         {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceListStorageProcedure:          {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceListResourcesProcedure:        {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceListInsightsProcedure:         {role: store.RoleViewer, scoped: true},
	pbconnect.MetricsServiceGetMemorySuggestionsProcedure: {role: store.RoleAdmin},
	pbconnect.MetricsServiceSetMemorySuggestionsProcedure: {role: store.RoleAdmin},

	pbconnect.JobServiceGetProcedure:        {role: store.RoleViewer, scoped: true},
	pbconnect.JobServiceListProcedure:       {role: store.RoleViewer},
	pbconnect.JobServiceGetRequestProcedure: {role: store.RoleViewer, scoped: true},
	pbconnect.EventServiceListProcedure:     {role: store.RoleViewer},
	pbconnect.EventServiceWatchProcedure:    {role: store.RoleViewer},
}

// caller is the approved device behind a call.
type caller struct{ store.Device }

// can reports whether a grant covers the node or the stack.
func (c caller) can(role store.Role, nodeID, stack string) bool {
	return slices.ContainsFunc(c.Grants, func(grant store.Grant) bool {
		cluster := grant.NodeID == "" && grant.Stack == ""
		covers := cluster || grant.NodeID != "" && grant.NodeID == nodeID || grant.Stack != "" && grant.Stack == stack
		return covers && grant.Role.Includes(role)
	})
}

func (c caller) require(role store.Role, nodeID, stack string) error {
	if !c.can(role, nodeID, stack) {
		return connect.NewError(connect.CodePermissionDenied, errDenied)
	}
	return nil
}

// allows checks everything that does not depend on the object of the call.
func (r rule) allows(c caller) bool {
	if !r.scoped {
		return c.can(r.role, "", "")
	}
	return slices.ContainsFunc(c.Grants, func(grant store.Grant) bool { return grant.Role.Includes(r.role) })
}

type (
	peerKeyContext struct{}
	callerContext  struct{}
)

// withPeerKey passes the key that TLS proved to the handlers.
func withPeerKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.TLS == nil {
			http.Error(writer, "TLS is required", http.StatusForbidden)
			return
		}
		key, err := identity.PeerKey(*request.TLS)
		if err != nil {
			http.Error(writer, "a client key is required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(writer, request.WithContext(context.WithValue(request.Context(), peerKeyContext{}, key)))
	})
}

func peerKey(ctx context.Context) identity.PublicKey {
	key, _ := ctx.Value(peerKeyContext{}).(identity.PublicKey)
	return key
}

func callerOf(ctx context.Context) caller {
	device, _ := ctx.Value(callerContext{}).(caller)
	return device
}

// guard checks the rights of each call and hides internal errors.
type guard struct{ *Controller }

func (g guard) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
		ctx, err := g.authorize(ctx, request.Spec().Procedure)
		if err != nil {
			return nil, err
		}
		response, err := next(ctx, request)
		if addresses := g.tailnetAddresses.Load(); err == nil && addresses != nil && !rules[request.Spec().Procedure].open {
			response.Header().Set(remote.TailnetHeader, strings.Join(*addresses, ","))
		}
		return response, g.publicError(request.Spec().Procedure, err)
	}
}

func (g guard) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler ends a stream when the device loses its rights.
func (g guard) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, connection connect.StreamingHandlerConn) error {
		procedure := connection.Spec().Procedure
		ctx, err := g.authorize(ctx, procedure)
		if err != nil {
			return err
		}
		if !rules[procedure].open {
			var cancel context.CancelCauseFunc
			ctx, cancel = context.WithCancelCause(ctx)
			defer cancel(nil)
			go g.recheck(ctx, procedure, cancel)
		}
		err = next(ctx, connection)
		var lost *connect.Error
		if errors.As(context.Cause(ctx), &lost) {
			return lost
		}
		return g.publicError(procedure, err)
	}
}

func (g guard) recheck(ctx context.Context, procedure string, cancel context.CancelCauseFunc) {
	ticker := time.NewTicker(recheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			before := callerOf(ctx)
			now, err := g.authorize(ctx, procedure)
			if err == nil && !slices.Equal(before.Grants, callerOf(now).Grants) {
				// The stream may cover a node or a stack that a grant no longer includes.
				err = connect.NewError(connect.CodePermissionDenied, errors.New("the rights of this device changed"))
			}
			if err != nil {
				cancel(err)
				return
			}
		}
	}
}

func (g guard) authorize(ctx context.Context, procedure string) (context.Context, error) {
	needed, known := rules[procedure]
	if !known {
		return nil, connect.NewError(connect.CodePermissionDenied, errDenied)
	}
	if needed.open {
		return ctx, nil
	}
	var device store.Device
	err := g.store.Read(ctx, func(tx *store.Tx) (err error) {
		device, err = tx.DeviceByKey(peerKey(ctx))
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, connect.NewError(connect.CodeUnauthenticated, errUnknown)
	case err != nil:
		return nil, g.publicError(procedure, err)
	case !device.Approved:
		return nil, connect.NewError(connect.CodePermissionDenied, errPending)
	case !needed.allows(caller{device}):
		return nil, connect.NewError(connect.CodePermissionDenied, errDenied)
	}
	return context.WithValue(ctx, callerContext{}, caller{device}), nil
}

// publicError gives each known error its code. Everything else stays in the log.
func (g guard) publicError(procedure string, err error) error {
	var public *connect.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &public):
		return err
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, store.ErrVersion):
		return connect.NewError(connect.CodeAborted, err)
	case errors.Is(err, store.ErrRequestReused):
		return connect.NewError(connect.CodeAlreadyExists, err)
	case errors.Is(err, store.ErrInvitation):
		return connect.NewError(connect.CodeUnauthenticated, err)
	case errors.Is(err, store.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	}
	g.log.Error("a call failed", "procedure", procedure, "error", err)
	return connect.NewError(connect.CodeInternal, errInternal)
}
