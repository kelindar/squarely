package bitmap

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

//go:embed snapper.wasm
var snapperWasm []byte

type Snapper struct {
	runtime wazero.Runtime
	module  api.Module
	alloc   api.Function
	dealloc api.Function
	process api.Function
	getLen  api.Function
}

func NewSnapper(ctx context.Context) (*Snapper, error) {
	r := wazero.NewRuntime(ctx)
	wasi_snapshot_preview1.MustInstantiate(ctx, r)

	mod, err := r.Instantiate(ctx, snapperWasm)
	if err != nil {
		return nil, fmt.Errorf("failed to instantiate wasm: %w", err)
	}

	alloc := mod.ExportedFunction("allocate")
	dealloc := mod.ExportedFunction("deallocate")
	process := mod.ExportedFunction("process_image_wasm")
	getLen := mod.ExportedFunction("get_output_length")

	if alloc == nil || dealloc == nil || process == nil || getLen == nil {
		return nil, fmt.Errorf("wasm module missing required exports")
	}

	return &Snapper{
		runtime: r, module: mod, alloc: alloc, dealloc: dealloc, process: process, getLen: getLen,
	}, nil
}

func (s *Snapper) Close(ctx context.Context) {
	s.runtime.Close(ctx)
}

func (s *Snapper) Process(ctx context.Context, input []byte, kColors int) ([]byte, error) {
	size := uint64(len(input))
	allocRes, err := s.alloc.Call(ctx, size)
	if err != nil || len(allocRes) == 0 {
		return nil, fmt.Errorf("failed allocating memory in wasm: %w", err)
	}
	ptr := allocRes[0]
	defer s.dealloc.Call(ctx, ptr, size)

	if !s.module.Memory().Write(uint32(ptr), input) {
		return nil, fmt.Errorf("failed writing input to wasm memory")
	}

	procRes, err := s.process.Call(ctx, ptr, size, uint64(kColors))
	if err != nil || len(procRes) == 0 {
		return nil, fmt.Errorf("failed calling process: %w", err)
	}
	outPtr := procRes[0]
	if outPtr == 0 {
		return nil, fmt.Errorf("processing in wasm failed (returned null pointer)")
	}

	lenRes, err := s.getLen.Call(ctx)
	if err != nil || len(lenRes) == 0 {
		return nil, fmt.Errorf("failed to get output length: %w", err)
	}
	outLen := lenRes[0]

	// Wasm returning the output array ownership
	defer s.dealloc.Call(ctx, outPtr, outLen)

	output, ok := s.module.Memory().Read(uint32(outPtr), uint32(outLen))
	if !ok {
		return nil, fmt.Errorf("failed reading output from wasm memory")
	}

	res := make([]byte, outLen)
	copy(res, output)

	return res, nil
}
