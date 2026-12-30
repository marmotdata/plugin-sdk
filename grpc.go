package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/marmotdata/plugin-sdk/proto"
)

// grpcServer runs inside the plugin process and adapts the gRPC service
// onto the plugin author's Source implementation.
type grpcServer struct {
	proto.UnimplementedSourceServer
	meta   Meta
	source Source
	// validateMu serialises Validate, which plugins write their config from: a long-running query process takes concurrent calls for several sources, and plugins are written for one call at a time.
	validateMu sync.Mutex
}

// validate runs the plugin's Validate one call at a time.
func (s *grpcServer) validate(config RawConfig) (RawConfig, error) {
	s.validateMu.Lock()
	defer s.validateMu.Unlock()
	return s.source.Validate(config)
}

func (s *grpcServer) GetMeta(ctx context.Context, req *proto.GetMetaRequest) (*proto.GetMetaResponse, error) {
	data, err := json.Marshal(s.meta)
	if err != nil {
		return nil, fmt.Errorf("marshaling plugin meta: %w", err)
	}
	return &proto.GetMetaResponse{MetaJson: data}, nil
}

func (s *grpcServer) Validate(ctx context.Context, req *proto.ValidateRequest) (*proto.ValidateResponse, error) {
	var config RawConfig
	if err := json.Unmarshal(req.ConfigJson, &config); err != nil {
		return nil, fmt.Errorf("unmarshaling config: %w", err)
	}

	validated, err := s.validate(config)
	if err != nil {
		return nil, validationStatus(err)
	}

	data, err := json.Marshal(validated)
	if err != nil {
		return nil, fmt.Errorf("marshaling validated config: %w", err)
	}
	return &proto.ValidateResponse{ConfigJson: data}, nil
}

// validationStatus carries a plugin's refusal of a config across the wire:
// ValidationErrors as InvalidArgument with each setting a field violation,
// so the host gets them back field by field, and any other error as
// InvalidArgument with its own text.
func validationStatus(err error) error {
	var verrs ValidationErrors
	if !errors.As(err, &verrs) {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	violations := make([]*errdetails.BadRequest_FieldViolation, len(verrs.Errors))
	for i, e := range verrs.Errors {
		violations[i] = &errdetails.BadRequest_FieldViolation{Field: e.Field, Description: e.Message}
	}
	st, detailErr := status.New(codes.InvalidArgument, verrs.Error()).WithDetails(&errdetails.BadRequest{FieldViolations: violations})
	if detailErr != nil {
		return status.Error(codes.InvalidArgument, verrs.Error())
	}
	return st.Err()
}

// validationFromStatus reads a refusal from validationStatus back: the
// ValidationErrors the plugin returned, or an error with the plugin's own
// text, without gRPC's "rpc error: code = ... desc =" wrapper, which means
// nothing to the person whose settings were refused.
func validationFromStatus(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	for _, detail := range st.Details() {
		if br, isBadRequest := detail.(*errdetails.BadRequest); isBadRequest && len(br.GetFieldViolations()) > 0 {
			verrs := ValidationErrors{Errors: make([]ValidationError, len(br.GetFieldViolations()))}
			for i, v := range br.GetFieldViolations() {
				verrs.Errors[i] = ValidationError{Field: v.GetField(), Message: v.GetDescription()}
			}
			return verrs
		}
	}
	if st.Code() == codes.InvalidArgument || st.Code() == codes.Unknown {
		return errors.New(st.Message())
	}
	return err
}

func (s *grpcServer) Discover(ctx context.Context, req *proto.DiscoverRequest) (*proto.DiscoverResponse, error) {
	var config RawConfig
	if err := json.Unmarshal(req.ConfigJson, &config); err != nil {
		return nil, fmt.Errorf("unmarshaling config: %w", err)
	}

	// Plugin authors typically write Validate to parse the raw config
	// and save the result on the Source (s.config = config), and write
	// Discover to read s.config. That works when both methods run on
	// one long-lived object, but that is not how Marmot calls plugins:
	// for every RPC it starts a new plugin process, makes the one
	// call, and kills the process. Validate and Discover therefore run
	// in different processes on different Source instances, and the
	// instance handling Discover has a nil s.config unless Validate
	// runs again here first.
	validated, err := s.validate(config)
	if err != nil {
		return nil, err
	}
	if validated == nil {
		validated = config
	}
	ctx, err = withIdentity(ctx, validated, req.IdentityTokenFile)
	if err != nil {
		return nil, err
	}

	if req.AcceptsNotRead {
		ctx = AcceptNotRead(ctx)
	}

	result, err := s.source.Discover(ctx, config)
	if err != nil {
		return nil, err
	}
	if err := checkDeclaredSections(s.meta.Permissions, result); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := checkNotRead(result, req.AcceptsNotRead); err != nil {
		return nil, err
	}
	result.cleanIdentifiers()

	data, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshaling discovery result: %w", err)
	}
	return &proto.DiscoverResponse{ResultJson: data}, nil
}

func (s *grpcServer) FetchSampleData(ctx context.Context, req *proto.FetchSampleDataRequest) (*proto.FetchSampleDataResponse, error) {
	fetcher, ok := s.source.(DataFetcher)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "plugin does not support data preview")
	}

	var config RawConfig
	if err := json.Unmarshal(req.ConfigJson, &config); err != nil {
		return nil, fmt.Errorf("unmarshaling config: %w", err)
	}

	var a Asset
	if err := json.Unmarshal(req.AssetJson, &a); err != nil {
		return nil, fmt.Errorf("unmarshaling asset: %w", err)
	}

	ctx, err := withIdentity(ctx, config, req.IdentityTokenFile)
	if err != nil {
		return nil, err
	}

	columnNames, rows, err := fetcher.FetchSampleData(ctx, config, &a)
	if err != nil {
		return nil, err
	}

	data, err := json.Marshal(SampleData{ColumnNames: columnNames, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("marshaling sample data: %w", err)
	}
	return &proto.FetchSampleDataResponse{ResultJson: data}, nil
}

func (s *grpcServer) PlanQuery(ctx context.Context, req *proto.PlanQueryRequest) (*proto.PlanQueryResponse, error) {
	querier, ok := s.source.(Querier)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "plugin does not support queries")
	}

	config, queryReq, err := decodeQueryRequest(req.ConfigJson, req.QueryJson)
	if err != nil {
		return nil, err
	}

	// Validate runs first for the same reason it does in Discover: the
	// author's Source may cache parsed config on itself and this RPC can
	// arrive on a fresh process.
	validated, err := s.validate(config)
	if err != nil {
		return nil, err
	}
	if validated == nil {
		validated = config
	}
	ctx, err = withIdentity(ctx, validated, req.IdentityTokenFile)
	if err != nil {
		return nil, err
	}

	plan, err := querier.PlanQuery(ctx, config, queryReq)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return &proto.PlanQueryResponse{}, nil
	}

	data, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("marshaling query plan: %w", err)
	}
	return &proto.PlanQueryResponse{PlanJson: data}, nil
}

func (s *grpcServer) ExecuteQuery(req *proto.ExecuteQueryRequest, stream proto.Source_ExecuteQueryServer) error {
	querier, ok := s.source.(Querier)
	if !ok {
		return status.Error(codes.Unimplemented, "plugin does not support queries")
	}

	config, queryReq, err := decodeQueryRequest(req.ConfigJson, req.QueryJson)
	if err != nil {
		return err
	}

	validated, err := s.validate(config)
	if err != nil {
		return err
	}
	if validated == nil {
		validated = config
	}
	ctx, err := withIdentity(stream.Context(), validated, req.IdentityTokenFile)
	if err != nil {
		return err
	}

	return querier.ExecuteQuery(ctx, config, queryReq, func(chunk QueryResultChunk) error {
		data, err := json.Marshal(chunk)
		if err != nil {
			return fmt.Errorf("marshaling result chunk: %w", err)
		}
		return stream.Send(&proto.ExecuteQueryChunk{ChunkJson: data})
	})
}

func decodeQueryRequest(configJSON, queryJSON []byte) (RawConfig, QueryRequest, error) {
	var config RawConfig
	if err := json.Unmarshal(configJSON, &config); err != nil {
		return nil, QueryRequest{}, fmt.Errorf("unmarshaling config: %w", err)
	}

	var queryReq QueryRequest
	if err := json.Unmarshal(queryJSON, &queryReq); err != nil {
		return nil, QueryRequest{}, fmt.Errorf("unmarshaling query request: %w", err)
	}
	return config, queryReq, nil
}

// withBrokeredIdentity is withIdentity for a plugin that runs sandboxed.
func withBrokeredIdentity(ctx context.Context, config RawConfig, file string) (context.Context, error) {
	if file != "" {
		return ctx, fmt.Errorf("%w: the host sent an identity token file, which a sandboxed plugin is never given", ErrAmbientCredentials)
	}
	if !Federated(config) {
		return ctx, nil
	}
	if !declaresCapability(CapabilityWorkloadIdentity) {
		return ctx, fmt.Errorf("%w: this configuration signs in with Marmot's identity, which a sandboxed plugin gets only when its marmot-plugin.yaml declares it; add %q to permissions.capabilities", ErrAmbientCredentials, CapabilityWorkloadIdentity)
	}
	tokens, err := startTokenFile(ctx, brokeredIdentityToken, Audience(config))
	if err != nil {
		return ctx, err
	}
	// The call's context ends when the call does, and the token goes with it.
	go func() {
		<-ctx.Done()
		_ = tokens.Stop()
	}()
	return WithIdentityTokenFile(ctx, tokens.path), nil
}

// served holds what the plugin process declared when it started serving, for the checks that run on each call.
var served struct {
	mu          sync.Mutex
	permissions *Permissions
}

func setServedPermissions(permissions *Permissions) {
	served.mu.Lock()
	defer served.mu.Unlock()
	served.permissions = permissions
}

// declaresCapability reports whether the manifest this plugin process serves with declares capability.
func declaresCapability(capability Capability) bool {
	served.mu.Lock()
	defer served.mu.Unlock()
	return served.permissions != nil && served.permissions.HasCapability(capability)
}

// grpcClient runs inside the host process and adapts RemoteSource calls
// onto the plugin's gRPC service.
type grpcClient struct {
	client proto.SourceClient
	// brokered is set for a plugin the host runs sandboxed, which is never handed Marmot's identity as a file.
	brokered bool
	// identity is set when the host answers a sandboxed plugin's requests for an identity token.
	identity bool
}

// identityFor is the package's identityFor for this plugin. A sandboxed plugin is never sent a token file, which names a path on the host: it asks the host for its token over the Host service, so nothing is minted here, and without an IdentityHandler a config that signs in with Marmot's identity is refused before the plugin runs.
func (c *grpcClient) identityFor(ctx context.Context, config RawConfig) (string, func() error, error) {
	if !c.brokered {
		return identityFor(ctx, config)
	}
	if Federated(config) && !c.identity {
		return "", func() error { return nil }, fmt.Errorf("%w: this configuration signs in with Marmot's identity, which this host does not give a sandboxed plugin", ErrAmbientCredentials)
	}
	return "", func() error { return nil }, nil
}

func (c *grpcClient) GetMeta(ctx context.Context) (*Meta, error) {
	resp, err := c.client.GetMeta(ctx, &proto.GetMetaRequest{})
	if err != nil {
		return nil, err
	}

	var meta Meta
	if err := json.Unmarshal(resp.MetaJson, &meta); err != nil {
		return nil, fmt.Errorf("unmarshaling plugin meta: %w", err)
	}
	return &meta, nil
}

func (c *grpcClient) Validate(ctx context.Context, config RawConfig) (RawConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling config: %w", err)
	}

	resp, err := c.client.Validate(ctx, &proto.ValidateRequest{ConfigJson: data})
	if err != nil {
		return nil, validationFromStatus(err)
	}

	var validated RawConfig
	if err := json.Unmarshal(resp.ConfigJson, &validated); err != nil {
		return nil, fmt.Errorf("unmarshaling validated config: %w", err)
	}
	return validated, nil
}

func (c *grpcClient) Discover(ctx context.Context, config RawConfig) (*DiscoveryResult, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling config: %w", err)
	}

	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Discover(ctx, &proto.DiscoverRequest{ConfigJson: data, IdentityTokenFile: tokenFile, AcceptsNotRead: AcceptsNotRead(ctx)})
	if stopErr := stop(); stopErr != nil && err != nil {
		// A stale token is the likeliest cause of a late failure.
		err = fmt.Errorf("%w (%v)", err, stopErr)
	}
	if err != nil {
		return nil, certificateFromStatus(err)
	}

	var result DiscoveryResult
	if err := json.Unmarshal(resp.ResultJson, &result); err != nil {
		return nil, fmt.Errorf("unmarshaling discovery result: %w", err)
	}
	return &result, nil
}

func (c *grpcClient) FetchSampleData(ctx context.Context, config RawConfig, a *Asset) ([]string, [][]any, error) {
	configData, err := json.Marshal(config)
	if err != nil {
		return nil, nil, fmt.Errorf("marshaling config: %w", err)
	}

	assetData, err := json.Marshal(a)
	if err != nil {
		return nil, nil, fmt.Errorf("marshaling asset: %w", err)
	}

	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return nil, nil, err
	}
	resp, err := c.client.FetchSampleData(ctx, &proto.FetchSampleDataRequest{
		ConfigJson:        configData,
		AssetJson:         assetData,
		IdentityTokenFile: tokenFile,
	})
	if stopErr := stop(); stopErr != nil && err != nil {
		err = fmt.Errorf("%w (%v)", err, stopErr)
	}
	if err != nil {
		return nil, nil, err
	}

	var result SampleData
	if err := json.Unmarshal(resp.ResultJson, &result); err != nil {
		return nil, nil, fmt.Errorf("unmarshaling sample data: %w", err)
	}
	return result.ColumnNames, result.Rows, nil
}

// withIdentity attaches the token file the host minted for this call.
// A federated config that arrived without one is refused here, before
// the plugin builds a credential that would fail less clearly.
//
// A plugin the host runs sandboxed (see Brokered) is never sent a file. When its manifest declares the workload_identity capability, the token is asked of the host instead and kept fresh in a file of the plugin's own for as long as the call runs, so everything that reads IdentityTokenFile works the same in both modes.
func withIdentity(ctx context.Context, config RawConfig, file string) (context.Context, error) {
	if Brokered() {
		return withBrokeredIdentity(ctx, config, file)
	}
	if file == "" {
		if Federated(config) {
			return ctx, fmt.Errorf("%w: the host sent none for audience %q", ErrNoIdentityToken, Audience(config))
		}
		return ctx, nil
	}
	return WithIdentityTokenFile(ctx, file), nil
}

func (c *grpcClient) PlanQuery(ctx context.Context, config RawConfig, req QueryRequest) (*QueryPlan, error) {
	configData, queryData, err := encodeQueryRequest(config, req)
	if err != nil {
		return nil, err
	}

	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.PlanQuery(ctx, &proto.PlanQueryRequest{
		ConfigJson:        configData,
		QueryJson:         queryData,
		IdentityTokenFile: tokenFile,
	})
	if stopErr := stop(); stopErr != nil && err != nil {
		err = fmt.Errorf("%w (%v)", err, stopErr)
	}
	if err != nil {
		return nil, err
	}
	if len(resp.PlanJson) == 0 {
		return nil, nil
	}

	var plan QueryPlan
	if err := json.Unmarshal(resp.PlanJson, &plan); err != nil {
		return nil, fmt.Errorf("unmarshaling query plan: %w", err)
	}
	return &plan, nil
}

func (c *grpcClient) ExecuteQuery(ctx context.Context, config RawConfig, req QueryRequest) (QueryStream, error) {
	configData, queryData, err := encodeQueryRequest(config, req)
	if err != nil {
		return nil, err
	}

	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return nil, err
	}
	// The stream outlives this call, so it gets its own cancel and keeps
	// the identity token file alive until the caller closes it.
	streamCtx, cancel := context.WithCancel(ctx)
	stream, err := c.client.ExecuteQuery(streamCtx, &proto.ExecuteQueryRequest{
		ConfigJson:        configData,
		QueryJson:         queryData,
		IdentityTokenFile: tokenFile,
	})
	if err != nil {
		cancel()
		if stopErr := stop(); stopErr != nil {
			err = fmt.Errorf("%w (%v)", err, stopErr)
		}
		return nil, err
	}
	return &grpcQueryStream{stream: stream, cancel: cancel, stop: stop}, nil
}

func encodeQueryRequest(config RawConfig, req QueryRequest) ([]byte, []byte, error) {
	configData, err := json.Marshal(config)
	if err != nil {
		return nil, nil, fmt.Errorf("marshaling config: %w", err)
	}

	queryData, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("marshaling query request: %w", err)
	}
	return configData, queryData, nil
}

// grpcQueryStream adapts the generated gRPC stream onto QueryStream.
type grpcQueryStream struct {
	stream proto.Source_ExecuteQueryClient
	cancel context.CancelFunc
	stop   func() error
}

func (s *grpcQueryStream) Recv() (*QueryResultChunk, error) {
	msg, err := s.stream.Recv()
	if err != nil {
		return nil, err
	}

	var chunk QueryResultChunk
	if err := json.Unmarshal(msg.ChunkJson, &chunk); err != nil {
		return nil, fmt.Errorf("unmarshaling result chunk: %w", err)
	}
	return &chunk, nil
}

// Close cancels the stream, which also stops the plugin's ExecuteQuery
// when the caller stops reading early, and releases the identity token.
func (s *grpcQueryStream) Close() error {
	s.cancel()
	return s.stop()
}

func (s *grpcServer) PlanTool(ctx context.Context, req *proto.PlanToolRequest) (*proto.PlanToolResponse, error) {
	toolset, config, toolReq, ctx, err := s.prepareTool(ctx, req.ConfigJson, req.ToolJson, req.IdentityTokenFile, false)
	if err != nil {
		return nil, err
	}

	plan, err := toolset.PlanTool(ctx, config, toolReq)
	if err != nil {
		return nil, err
	}
	// A plan with no precondition could never bind an execution to what
	// was previewed, so it is a plugin bug rather than a plan.
	if plan == nil || plan.Precondition == "" {
		return nil, fmt.Errorf("plugin returned a plan for %s without a precondition", toolReq.Tool)
	}

	data, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("marshaling tool plan: %w", err)
	}
	return &proto.PlanToolResponse{PlanJson: data}, nil
}

func (s *grpcServer) ExecuteTool(ctx context.Context, req *proto.ExecuteToolRequest) (*proto.ExecuteToolResponse, error) {
	toolset, config, toolReq, ctx, err := s.prepareTool(ctx, req.ConfigJson, req.ToolJson, req.IdentityTokenFile, true)
	if err != nil {
		return nil, err
	}

	result, err := toolset.ExecuteTool(ctx, config, toolReq)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("plugin returned no result for %s", toolReq.Tool)
	}
	spec := s.toolSpec(toolReq.Tool)
	checkUndo(s.meta.Tools, spec, result)
	if !spec.ReadOnly() && (len(result.Output) > 0 || result.Untrusted) {
		// Output is for reads; a write describes its change in Before
		// and After, which a host shows for review.
		result.Output, result.Untrusted = nil, false
		result.Warnings = append(result.Warnings, "the plugin returned read output for a tool that is not a read; it was dropped")
	}

	data, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshaling tool result: %w", err)
	}
	// Refused whole rather than cut, so a host never mistakes part of an
	// answer for all of it.
	if spec.ReadOnly() && len(data) > MaxReadOutputBytes {
		return nil, status.Errorf(codes.ResourceExhausted, "the result of %s is %d bytes, above the %d a read may return; narrow the read", toolReq.Tool, len(data), MaxReadOutputBytes)
	}
	return &proto.ExecuteToolResponse{ResultJson: data}, nil
}

// prepareTool is the gate every tool passes before the plugin sees it:
// the request is checked against the manifest Serve captured at start, not
// one the plugin could return differently now, its parameters are
// normalised, DryRun is set by which RPC this is, and Validate runs for the
// same reason it does in Discover.
func (s *grpcServer) prepareTool(ctx context.Context, configJSON, toolJSON []byte, tokenFile string, execute bool) (Toolset, RawConfig, ToolRequest, context.Context, error) {
	toolset, ok := s.source.(Toolset)
	if !ok {
		return nil, nil, ToolRequest{}, ctx, status.Error(codes.Unimplemented, "plugin does not support tools")
	}

	var config RawConfig
	if err := json.Unmarshal(configJSON, &config); err != nil {
		return nil, nil, ToolRequest{}, ctx, fmt.Errorf("unmarshaling config: %w", err)
	}
	var req ToolRequest
	if err := json.Unmarshal(toolJSON, &req); err != nil {
		return nil, nil, ToolRequest{}, ctx, fmt.Errorf("unmarshaling tool request: %w", err)
	}

	spec, err := CheckToolRequest(s.meta.Tools, req, execute)
	if err != nil {
		return nil, nil, ToolRequest{}, ctx, status.Error(codes.InvalidArgument, err.Error())
	}
	req.Params = normalizeParams(spec, req.Params)
	req.DryRun = !execute

	validated, err := s.validate(config)
	if err != nil {
		return nil, nil, ToolRequest{}, ctx, err
	}
	if validated == nil {
		validated = config
	}
	ctx, err = withIdentity(ctx, validated, tokenFile)
	if err != nil {
		return nil, nil, ToolRequest{}, ctx, err
	}
	return toolset, config, req, ctx, nil
}

// managedReason and managedDomain mark the ErrorInfo a ManagedError travels in, managedKey holds its managers as JSON-encoded []Management and managedTargetKey its TargetMRN when it has one.
const (
	managedReason    = "TARGET_MANAGED"
	managedDomain    = "plugin-sdk.marmotdata.io"
	managedKey       = "managed"
	managedTargetKey = "target_mrn"
)

func (e *ManagedError) Error() string {
	if e.Message == "" {
		return "the target is managed by something else"
	}
	return e.Message
}

// GRPCStatus lets gRPC carry the refusal, also when a plugin or host wraps it, and keeps status.Code working on it.
func (e *ManagedError) GRPCStatus() *status.Status {
	st := status.New(codes.FailedPrecondition, e.Error())
	managed, err := json.Marshal(e.Managed)
	if err != nil {
		return st
	}
	metadata := map[string]string{managedKey: string(managed)}
	if e.TargetMRN != "" {
		metadata[managedTargetKey] = e.TargetMRN
	}
	detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: managedReason, Domain: managedDomain, Metadata: metadata})
	if err != nil {
		return st
	}
	return detailed
}

// managedFromStatus reads a ManagedError back from a plugin's reply and returns any other error as it is. Managers it cannot read leave the list empty, since the target is still managed.
func managedFromStatus(err error) error {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.FailedPrecondition {
		return err
	}
	for _, detail := range st.Details() {
		info, isInfo := detail.(*errdetails.ErrorInfo)
		if !isInfo || info.GetReason() != managedReason || info.GetDomain() != managedDomain {
			continue
		}
		managed := &ManagedError{Message: st.Message(), TargetMRN: info.GetMetadata()[managedTargetKey]}
		if json.Unmarshal([]byte(info.GetMetadata()[managedKey]), &managed.Managed) != nil {
			managed.Managed = nil
		}
		return managed
	}
	return err
}

func (s *grpcServer) toolSpec(name string) ToolSpec {
	for _, spec := range s.meta.Tools {
		if spec.Name == name {
			return spec
		}
	}
	return ToolSpec{}
}

func (c *grpcClient) PlanTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolPlan, error) {
	var plan ToolPlan
	err := c.callTool(ctx, config, req, func(configData, toolData []byte, tokenFile string) ([]byte, error) {
		resp, err := c.client.PlanTool(ctx, &proto.PlanToolRequest{
			ConfigJson:        configData,
			ToolJson:          toolData,
			IdentityTokenFile: tokenFile,
		})
		if err != nil {
			return nil, err
		}
		return resp.PlanJson, nil
	}, &plan)
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

func (c *grpcClient) ExecuteTool(ctx context.Context, config RawConfig, req ToolRequest) (*ToolResult, error) {
	var result ToolResult
	err := c.callTool(ctx, config, req, func(configData, toolData []byte, tokenFile string) ([]byte, error) {
		resp, err := c.client.ExecuteTool(ctx, &proto.ExecuteToolRequest{
			ConfigJson:        configData,
			ToolJson:          toolData,
			IdentityTokenFile: tokenFile,
		})
		if err != nil {
			return nil, err
		}
		return resp.ResultJson, nil
	}, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// callTool encodes a tool call, holds the identity token for its
// length and decodes the reply into out.
func (c *grpcClient) callTool(ctx context.Context, config RawConfig, req ToolRequest, call func(configData, toolData []byte, tokenFile string) ([]byte, error), out any) error {
	configData, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	toolData, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshaling tool request: %w", err)
	}

	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return err
	}
	data, err := call(configData, toolData, tokenFile)
	err = managedFromStatus(err)
	if stopErr := stop(); stopErr != nil && err != nil {
		err = fmt.Errorf("%w (%v)", err, stopErr)
	}
	if err != nil {
		return err
	}

	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unmarshaling tool reply: %w", err)
	}
	return nil
}

func (s *grpcServer) triggerSpec(name string) (TriggerSpec, bool) {
	for _, spec := range s.meta.Triggers {
		if spec.Name == name {
			return spec, true
		}
	}
	return TriggerSpec{}, false
}

// WatchTrigger runs one trigger and streams its events. The trigger and its
// params are checked against the manifest Serve captured, and every event
// against the trigger, before anything is sent.
func (s *grpcServer) WatchTrigger(req *proto.WatchTriggerRequest, stream proto.Source_WatchTriggerServer) error {
	watcher, ok := s.source.(Watcher)
	if !ok {
		return status.Error(codes.Unimplemented, "plugin does not support triggers")
	}
	spec, ok := s.triggerSpec(req.Trigger)
	if !ok {
		return status.Errorf(codes.InvalidArgument, "trigger %q is not in the plugin's manifest", req.Trigger)
	}

	var config RawConfig
	if err := json.Unmarshal(req.ConfigJson, &config); err != nil {
		return fmt.Errorf("unmarshaling config: %w", err)
	}
	var params map[string]any
	if len(req.ParamsJson) > 0 {
		if err := json.Unmarshal(req.ParamsJson, &params); err != nil {
			return status.Error(codes.InvalidArgument, "trigger parameters are not a JSON object")
		}
	}
	if err := ValidateTriggerParams(spec, params); err != nil {
		return status.Errorf(codes.InvalidArgument, "parameters of %s: %v", spec.Name, err)
	}
	params = NormalizeTriggerParams(spec, params)

	validated, err := s.validate(config)
	if err != nil {
		return err
	}
	if validated == nil {
		validated = config
	}
	ctx, err := withIdentity(stream.Context(), validated, req.IdentityTokenFile)
	if err != nil {
		return err
	}

	var sendMu sync.Mutex
	return watcher.Watch(ctx, config, spec.Name, params, func(ev TriggerEvent) error {
		ev.Trigger = spec.Name
		checked, err := CheckTriggerEvent(spec, ev)
		if err != nil {
			return fmt.Errorf("event not sent: %w", err)
		}
		data, err := json.Marshal(checked)
		if err != nil {
			return fmt.Errorf("marshaling trigger event: %w", err)
		}
		// A plugin may emit from several goroutines, and a gRPC stream
		// takes one sender at a time.
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(&proto.TriggerEventMessage{EventJson: data})
	})
}

func (c *grpcClient) WatchTrigger(ctx context.Context, config RawConfig, trigger string, params map[string]any) (TriggerStream, error) {
	configData, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshaling config: %w", err)
	}
	paramsData, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshaling trigger parameters: %w", err)
	}
	tokenFile, stop, err := c.identityFor(ctx, config)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	stream, err := c.client.WatchTrigger(streamCtx, &proto.WatchTriggerRequest{
		ConfigJson:        configData,
		Trigger:           trigger,
		ParamsJson:        paramsData,
		IdentityTokenFile: tokenFile,
	})
	if err != nil {
		cancel()
		if stopErr := stop(); stopErr != nil {
			err = fmt.Errorf("%w (%v)", err, stopErr)
		}
		return nil, err
	}
	return &grpcTriggerStream{stream: stream, cancel: cancel, stop: stop}, nil
}

// grpcTriggerStream adapts the generated stream onto TriggerStream.
type grpcTriggerStream struct {
	stream proto.Source_WatchTriggerClient
	cancel context.CancelFunc
	stop   func() error
}

func (s *grpcTriggerStream) Recv() (*TriggerEvent, error) {
	msg, err := s.stream.Recv()
	if err != nil {
		return nil, err
	}
	var ev TriggerEvent
	if err := json.Unmarshal(msg.EventJson, &ev); err != nil {
		return nil, fmt.Errorf("unmarshaling trigger event: %w", err)
	}
	return &ev, nil
}

// Close cancels the watch in the plugin and releases the identity token.
func (s *grpcTriggerStream) Close() error {
	s.cancel()
	return s.stop()
}
