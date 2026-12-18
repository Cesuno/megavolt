{
  description = "megavolt - Lightweight, high-performance MEGA desktop downloader";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = f:
        nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: {
        default = pkgs.buildGoModule {
          pname = "megavolt";
          version = "0.3.0";
          src = self;
          vendorHash = null;
          subPackages = [ "cmd/megavolt" ];
          ldflags = [ "-s" "-w" ];

          nativeBuildInputs = [
            pkgs.pkg-config
            pkgs.wrapGAppsHook4
          ];

          buildInputs = [
            pkgs.gtk4
            pkgs.adwaita-icon-theme
          ];

          postInstall = ''
            install -Dm644 /dev/stdin "$out/share/applications/megavolt.desktop" <<'EOF'
[Desktop Entry]
Name=megavolt
Comment=Lightweight high-performance MEGA downloader
Exec=megavolt %U
Icon=network-transmit-receive
Terminal=false
Type=Application
Categories=Network;FileTransfer;
EOF
          '';
        };
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gcc
            pkg-config
            gtk4
            adwaita-icon-theme
          ];
        };
      });
    };
}
