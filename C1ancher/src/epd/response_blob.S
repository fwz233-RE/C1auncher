#ifdef C1_EPD_RESPONSE_GZ_PATH
.section .rodata.c1_epd_response,"a",@progbits
.balign 16
.globl c1_epd_response_gz_data
.globl c1_epd_response_gz_end
c1_epd_response_gz_data:
    .incbin C1_EPD_RESPONSE_GZ_PATH
c1_epd_response_gz_end:
#endif
.section .note.GNU-stack,"",@progbits
