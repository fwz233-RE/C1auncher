#ifdef C1_IME_BUNDLE_ARCHIVE_PATH
.section .rodata.c1_ime_bundle,"a",@progbits
.balign 16
.globl c1_ime_bundle_data
.globl c1_ime_bundle_end
c1_ime_bundle_data:
    .incbin C1_IME_BUNDLE_ARCHIVE_PATH
c1_ime_bundle_end:
#endif
.section .note.GNU-stack,"",@progbits
