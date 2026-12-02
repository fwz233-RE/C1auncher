# CardenzaSynth for C1-Slim (host test & static MIPS32r2 cross-build)
ROOT_DIR := $(abspath ../..)
BUILD_HOST ?= build-host
BUILD_MIPS ?= build-mips
TOOLCHAIN := $(ROOT_DIR)/term-ime/integration/mips/toolchain.cmake
READELF ?= mipsel-linux-gnu-readelf
STRIP ?= mipsel-linux-gnu-strip
JOBS ?= 4

.PHONY: host host-test mips verify clean

host:
	cmake -S . -B $(BUILD_HOST) -DCMAKE_BUILD_TYPE=Release -DC1_BUILD_TESTS=ON
	cmake --build $(BUILD_HOST) -j$(JOBS)

host-test: host
	ctest --test-dir $(BUILD_HOST) --output-on-failure

mips:
	cmake -S . -B $(BUILD_MIPS) \
		-DCMAKE_TOOLCHAIN_FILE=$(TOOLCHAIN) \
		-DCMAKE_BUILD_TYPE=Release \
		-DC1_BUILD_TESTS=OFF \
		-DC1_STATIC_MIPS=ON
	cmake --build $(BUILD_MIPS) -j$(JOBS) --target cardenza-synth
	$(STRIP) --strip-unneeded -o $(BUILD_MIPS)/cardenza-synth.stripped $(BUILD_MIPS)/cardenza-synth

verify: mips
	$(READELF) -h -A $(BUILD_MIPS)/cardenza-synth.stripped
	! $(READELF) -l $(BUILD_MIPS)/cardenza-synth.stripped | grep -q INTERP
	! $(READELF) -d $(BUILD_MIPS)/cardenza-synth.stripped | grep -q NEEDED
	ls -lh $(BUILD_MIPS)/cardenza-synth $(BUILD_MIPS)/cardenza-synth.stripped

clean:
	rm -rf $(BUILD_HOST) $(BUILD_MIPS)
