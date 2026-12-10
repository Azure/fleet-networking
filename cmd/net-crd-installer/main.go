/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

// Package main contains the CRD installer utility for KubeFleet.
package main

import (
	"context"
	"flag"
	"fmt"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/cmd/net-crd-installer/utils"
)

var (
	mode                   = flag.String("mode", "", "Mode to run in: 'hub' or 'member' (required)")
	isE2ETest              = flag.Bool("e2e-test", false, "Whether this is running as part of E2E tests (default: false)")
	installAFDGatewayClass = flag.Bool("install-afd-gateway-class", false, "Install the default AFD GatewayClass (hub only; requires the GatewayClass CRD)")
)

const (
	crdPath = "/workspace/config/crd/bases"
)

func main() {
	klog.InitFlags(nil)
	flag.Parse()

	// Validate required flags.
	if *mode != "hub" && *mode != "member" {
		klog.Fatal("--mode flag must be either 'hub' or 'member'")
	}
	if *installAFDGatewayClass && *mode != "hub" {
		klog.Fatal("--install-afd-gateway-class requires --mode=hub")
	}

	klog.Infof("Starting network CRD installer in %s mode", *mode)
	klog.Infof("E2E test mode: %t", *isE2ETest)

	// Print all flags for debugging.
	flag.VisitAll(func(f *flag.Flag) {
		klog.V(2).InfoS("flag:", "name", f.Name, "value", f.Value)
	})

	// Set up controller-runtime logger.
	ctrl.SetLogger(zap.New(zap.UseDevMode(true)))

	// Create context for API operations.
	ctx := ctrl.SetupSignalHandler()

	// Get Kubernetes config using controller-runtime.
	config := ctrl.GetConfigOrDie()

	// Create a scheme that knows about CRD types.
	scheme := runtime.NewScheme()
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		klog.Fatalf("Failed to add apiextensions scheme: %v", err)
	}
	if *installAFDGatewayClass {
		if err := gatewayv1.Install(scheme); err != nil {
			klog.Fatalf("Failed to add Gateway API v1 scheme: %v", err)
		}
	}
	client, err := client.New(config, client.Options{
		Scheme: scheme,
	})

	if err != nil {
		klog.Fatalf("Failed to create Kubernetes client: %v", err)
	}

	// Install CRDs from the fixed location.
	if err := installCRDs(ctx, client, crdPath, *mode, *isE2ETest); err != nil {
		klog.Fatalf("Failed to install CRDs: %v", err)
	}

	klog.Infof("Successfully installed %s CRDs", *mode)

	if *installAFDGatewayClass {
		if err := utils.InstallAFDGatewayClass(ctx, client); err != nil {
			klog.Fatal(err)
		}
		klog.Info("Successfully ensured the default AFD GatewayClass")
	}
}

// installCRDs installs the CRDs from the specified directory based on the mode.
func installCRDs(ctx context.Context, client client.Client, crdPath, mode string, isE2ETest bool) error {
	// List of CRDs to install based on mode.
	crdsToInstall, err := utils.CollectCRDs(crdPath, mode, client.Scheme())
	if err != nil {
		return err
	}

	if len(crdsToInstall) == 0 {
		return fmt.Errorf("no CRDs found for mode %s in directory %s", mode, crdPath)
	}

	klog.Infof("Found %d CRDs to install for mode %s", len(crdsToInstall), mode)

	// Install each CRD.
	for i := range crdsToInstall {
		if err := utils.InstallCRD(ctx, client, &crdsToInstall[i], isE2ETest); err != nil {
			return err
		}
	}

	return nil
}
