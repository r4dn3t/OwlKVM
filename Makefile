.PHONY: test build-mac build-mac-universal build-mac-app build-mac-dmg build-linux build-pi build clean

test:
	go test -v ./...

build-mac:
	mkdir -p bin
	CGO_ENABLED=1 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" go build -o bin/owlkvm-darwin ./cmd/lankvm

build-mac-universal:
	mkdir -p bin
	CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 CGO_CFLAGS="-arch arm64 -mmacosx-version-min=13.0" CGO_LDFLAGS="-arch arm64 -mmacosx-version-min=13.0" go build -o bin/owlkvm-darwin-arm64 ./cmd/lankvm
	CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 CGO_CFLAGS="-arch x86_64 -mmacosx-version-min=13.0" CGO_LDFLAGS="-arch x86_64 -mmacosx-version-min=13.0" go build -o bin/owlkvm-darwin-amd64 ./cmd/lankvm
	lipo -create -output bin/owlkvm-darwin-universal bin/owlkvm-darwin-arm64 bin/owlkvm-darwin-amd64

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

build-mac-dmg: build-mac-universal
	rm -rf bin/OwlKVM.app bin/dmg-stage bin/OwlKVM-macOS-Universal.dmg
	mkdir -p bin/OwlKVM.app/Contents/MacOS bin/OwlKVM.app/Contents/Resources
	cp bin/owlkvm-darwin-universal bin/OwlKVM.app/Contents/MacOS/OwlKVM
	cp deploy/macos/Info.plist bin/OwlKVM.app/Contents/Info.plist
	cp deploy/macos/AppIcon.icns bin/OwlKVM.app/Contents/Resources/AppIcon.icns
	SIGN_ID=$$(security find-identity -v -p codesigning 2>/dev/null | awk -F'"' '/Apple Development/{print $$2; exit}'); \
	if [ -n "$$SIGN_ID" ]; then \
		codesign --force --deep --sign "$$SIGN_ID" bin/OwlKVM.app; \
	else \
		codesign --force --deep --sign - bin/OwlKVM.app 2>/dev/null || true; \
	fi
	mkdir -p bin/dmg-stage
	cp -R bin/OwlKVM.app bin/dmg-stage/OwlKVM.app
	ln -s /Applications bin/dmg-stage/Applications
	hdiutil create -volname "OwlKVM" -srcfolder bin/dmg-stage -ov -format UDZO bin/OwlKVM-macOS-Universal.dmg
	rm -rf bin/dmg-stage

build-linux:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/owlkvm-linux-amd64 ./cmd/lankvm

build-pi:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bin/owlkvm-linux-arm64 ./cmd/lankvm

build: build-mac-app build-linux build-pi

clean:
	rm -rf bin
