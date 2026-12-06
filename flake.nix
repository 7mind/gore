{
  description = "distage for Go";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      # the two Go releases the module is tested with
      packages = forAll (pkgs: {
        go = pkgs.go;
        go_1_26 = pkgs.go_1_26;
      });

      devShells = forAll (pkgs: {
        default = pkgs.mkShell {
          # scala-cli runs the upstream implementation when the conformance corpus is recorded
          packages = [ pkgs.go pkgs.gnumake pkgs.scala-cli ];
          GO126 = "${pkgs.go_1_26}/bin/go";
          GOTOOLCHAIN = "local";
        };
      });
    };
}
