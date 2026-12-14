{ lib
, buildGoModule
, fetchFromGitHub
}:

buildGoModule rec {
  pname = "nomctx";
  version = "0.4.1";

  src = ./.;

  vendorHash = "sha256-AbL7G8mOcQgc2oykVpe1g82JEBTb4p4dJ3XFPtZvp54=";

  ldflags = [ "-s" "-w" ];

  meta = with lib; {
    description = "Fast context switching for Nomad";
    homepage = "https://github.com/mr-karan/nomctx";
    license = licenses.mit;
    maintainers = [ ];
    mainProgram = "nomctx";
  };
}
