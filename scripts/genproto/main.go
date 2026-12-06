// Command genproto builds the pinned upstream's protobuf package without a
// system protoc installation. Its arguments are the checkout and final cache path.
package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/pluginpb"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: genproto CHECKOUT CACHE_PATH")
	}
	checkout, destination := os.Args[1], os.Args[2]
	if err := generate(checkout); err != nil {
		log.Fatal(err)
	}
	// Publish a complete checkout atomically. A concurrent setup can win the race.
	if err := os.Rename(checkout, destination); err != nil {
		if _, statErr := os.Stat(filepath.Join(destination, "sim/core/proto/api.pb.go")); statErr != nil {
			log.Fatal(err)
		}
	}
}

func generate(checkout string) error {
	root := filepath.Join(checkout, "proto")
	paths, err := filepath.Glob(filepath.Join(root, "*.proto"))
	if err != nil {
		return err
	}
	var names []string
	for _, path := range paths {
		names = append(names, filepath.Base(path))
	}
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{root}}),
	}
	files, err := compiler.Compile(context.Background(), names...)
	if err != nil {
		return err
	}

	// The protoc plugin protocol requires every dependency before its importers.
	req := &pluginpb.CodeGeneratorRequest{FileToGenerate: names,
		Parameter: proto.String("paths=source_relative,Mgoogle/protobuf/descriptor.proto=google.golang.org/protobuf/types/descriptorpb")}
	seen := map[string]bool{}
	var visit func(protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		for i := 0; i < file.Imports().Len(); i++ {
			visit(file.Imports().Get(i).FileDescriptor)
		}
		req.ProtoFile = append(req.ProtoFile, protodesc.ToFileDescriptorProto(file))
	}
	for _, file := range files {
		visit(file)
	}
	input, err := proto.Marshal(req)
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "tool", "protoc-gen-go")
	cmd.Stdin, cmd.Stderr = bytes.NewReader(input), os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return err
	}
	var response pluginpb.CodeGeneratorResponse
	if err := proto.Unmarshal(output, &response); err != nil {
		return err
	}
	if response.Error != nil {
		return fmt.Errorf("protoc-gen-go: %s", response.GetError())
	}
	for _, file := range response.File {
		path := filepath.Join(checkout, "sim/core/proto", file.GetName())
		if err := os.WriteFile(path, []byte(file.GetContent()), 0644); err != nil {
			return err
		}
	}
	return nil
}
