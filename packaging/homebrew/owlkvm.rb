cask "owlkvm" do
  version "0.1.0-beta.2"
  sha256 :no_check

  url "https://github.com/r4dn3t/OwlKVM/releases/download/v#{version}/OwlKVM-darwin-arm64.zip"
  name "OwlKVM"
  desc "TLS 1.3 LAN KVM for Linux, macOS, and Raspberry Pi with Vision gaze switching, 2D edge crossing, and OwlWatch"
  homepage "https://github.com/r4dn3t/OwlKVM"

  depends_on macos: ">= :monterey"

  app "OwlKVM.app"
end
