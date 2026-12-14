{ lib
, buildGoModule
, fetchFromGitHub
}:

buildGoModule rec {
  pname = "nomctx";
  version = "0.4.0";

  src = ./.;

  vendorHash = "sha256-0O5GpZPNIr6gWaemN1HJmA+y6Wt3kf46aKDnzs4EUI0=";

  ldflags = [ "-s" "-w" ];

  meta = with lib; {
    description = "Fast context switching for Nomad";
    homepage = "https://github.com/mr-karan/nomctx";
    license = licenses.mit;
    maintainers = [ ];
    mainProgram = "nomctx";
  };
}
