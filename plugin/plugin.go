package plugin

import (
	"context"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	pb "wt/plugin/proto"
)

// HookContext is the data passed to plugins at each lifecycle hook.
type HookContext struct {
	HookName     string
	BranchName   string
	BaseRef      string
	WorktreePath string
	SessionName  string
}

// WtPlugin is the interface that plugin binaries implement.
type WtPlugin interface {
	Hook(ctx context.Context, hookCtx *HookContext) error
}

// Handshake is shared between host and plugins.
var Handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  1,
	MagicCookieKey:   "WT_PLUGIN",
	MagicCookieValue: "wt",
}

// PluginMap is the map of plugin types for go-plugin.
var PluginMap = map[string]goplugin.Plugin{
	"wt": &GRPCPlugin{},
}

// GRPCPlugin implements go-plugin's GRPCPlugin interface.
type GRPCPlugin struct {
	goplugin.Plugin
	Impl WtPlugin
}

func (p *GRPCPlugin) GRPCServer(broker *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterWtPluginServer(s, &grpcServer{impl: p.Impl})
	return nil
}

func (p *GRPCPlugin) GRPCClient(ctx context.Context, broker *goplugin.GRPCBroker, c *grpc.ClientConn) (interface{}, error) {
	return &grpcClient{client: pb.NewWtPluginClient(c)}, nil
}

// grpcClient implements WtPlugin by calling the gRPC stub.
type grpcClient struct {
	client pb.WtPluginClient
}

func (c *grpcClient) Hook(ctx context.Context, hookCtx *HookContext) error {
	_, err := c.client.Hook(ctx, &pb.HookRequest{
		HookName:     hookCtx.HookName,
		BranchName:   hookCtx.BranchName,
		BaseRef:      hookCtx.BaseRef,
		WorktreePath: hookCtx.WorktreePath,
		SessionName:  hookCtx.SessionName,
	})
	return err
}

// grpcServer wraps a WtPlugin for the gRPC server side (inside the plugin binary).
type grpcServer struct {
	pb.UnimplementedWtPluginServer
	impl WtPlugin
}

func (s *grpcServer) Hook(ctx context.Context, req *pb.HookRequest) (*pb.HookResponse, error) {
	err := s.impl.Hook(ctx, &HookContext{
		HookName:     req.HookName,
		BranchName:   req.BranchName,
		BaseRef:      req.BaseRef,
		WorktreePath: req.WorktreePath,
		SessionName:  req.SessionName,
	})
	return &pb.HookResponse{}, err
}

// Serve starts the plugin gRPC server. Call this from the plugin binary's main().
func Serve(impl WtPlugin) {
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]goplugin.Plugin{
			"wt": &GRPCPlugin{Impl: impl},
		},
		GRPCServer: goplugin.DefaultGRPCServer,
	})
}
