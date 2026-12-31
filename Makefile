.PHONY: test build-mac build-mac-app build-linux build-pi build clean

test:
	go test -v ./...

build-mac:
	mkdir -p bin
	go build -o bin/owlkvm-darwin ./cmd/lankvm

build-mac-app: build-mac
	rm -rf bin/OwlKVM.app
	mkdir -p bin/OwlKVM.app/Contents/MacOS bin/OwlKVM.app/Contents/Resources
	cp bin/owlkvm-darwin bin/OwlKVM.app/Contents/MacOS/OwlKVM
	cp deploy/macos/Info.plist bin/OwlKVM.app/Contents/Info.plist
	cp deploy/macos/AppIcon.icns bin/OwlKVM.app/Contents/Resources/AppIcon.icns
	SIGN_ID=$$(security find-identity -v -p codesigning 2>/dev/null | awk -F'"' '/Apple Development/{print $$2; exit}'); \
	if [ -n "$$SIGN_ID" ]; then \
		codesign --force --deep --sign "$$SIGN_ID" bin/OwlKVM.app; \
	else \
		codesign --force --deep --sign - bin/OwlKVM.app 2>/dev/null || true; \
	fi

build-linux:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/owlkvm-linux-amd64 ./cmd/lankvm

build-pi:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bin/owlkvm-linux-arm64 ./cmd/lankvm

build: build-mac-app build-linux build-pi

clean:
	rm -rf bin
