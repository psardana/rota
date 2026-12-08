# Homebrew formula for Rota. Install with:
#   brew tap psardana/rota https://github.com/psardana/rota
#   brew install rota
# After each release, scripts/bump-formula.sh fills in url and sha256.
class Rota < Formula
  desc "Gatekeeper that shares one machine between coding agents and scripts"
  homepage "https://github.com/psardana/rota"
  url "https://github.com/psardana/rota/archive/refs/tags/v0.1.5.tar.gz"
  sha256 "8bc3125d76afdc780df37adfacda21d0e7f336d77d1d7f2202a2326d89db6925"
  license "MIT"
  head "https://github.com/psardana/rota.git", branch: "main"

  depends_on "go" => :build

  def install
    ENV["CGO_ENABLED"] = "0"
    system "go", "build", *std_go_args(ldflags: "-s -w -X main.version=#{version}"), "./cmd/rota"
  end

  def caveats
    <<~EOS
      Start Rota's background service (it starts at login from then on):
        rota service install
      Then open the dashboard:
        rota open
      The macOS menu bar app is in each release's Rota_*_macos.zip, or run
      the install script: https://github.com/psardana/rota#install
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/rota version")
    assert_match "rota_status", pipe_output("#{bin}/rota mcp",
      '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' + "\n")
  end
end
