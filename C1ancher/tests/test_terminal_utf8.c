#define _GNU_SOURCE 1
#include "services/terminal.h"
#include "platform/liveness.h"

#include <errno.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <termios.h>
#include <time.h>
#include <unistd.h>

static int failures;

static void expect(bool okay, const char *message)
{
    if (!okay) {
        fprintf(stderr, "FAIL: %s\n", message);
        ++failures;
    }
}

static int64_t now_ms(void)
{
    struct timespec value;
    (void)clock_gettime(CLOCK_MONOTONIC, &value);
    return (int64_t)value.tv_sec * 1000 + value.tv_nsec / 1000000;
}

static void pause_tick(void)
{
    struct timespec delay = {0, 10000000L};
    (void)nanosleep(&delay, NULL);
}

static bool wait_output(c1_terminal_session *session, const char *needle,
                        char *captured, size_t capacity)
{
    size_t used = 0U;
    int64_t deadline = now_ms() + 4000;
    if (capacity > 0U) captured[0] = '\0';
    while (now_ms() < deadline) {
        if (used + 1U < capacity) {
            ssize_t count = c1_terminal_read(session, captured + used, capacity - used - 1U);
            if (count > 0) {
                used += (size_t)count;
                captured[used] = '\0';
                if (strstr(captured, needle) != NULL) return true;
            }
        }
        pause_tick();
    }
    return false;
}

static void drain_terminal(c1_terminal_session *session)
{
    char buffer[2048];
    for (unsigned int i = 0; i < 32U; ++i) {
        if (c1_terminal_read(session, buffer, sizeof(buffer)) <= 0) break;
    }
}

static bool wait_idle_close(c1_terminal_session *session)
{
    int64_t deadline = now_ms() + 3000;
    while (now_ms() < deadline) {
        if (c1_terminal_close_idle(session)) return true;
        drain_terminal(session);
        pause_tick();
    }
    return false;
}

int main(void)
{
    static const char sample_zh[] = "\xe4\xb8\xad\xe5\x8d\x88\xe4\xb8\xad\xe6\x96\x87";
    static const char command_zh[] = "\025printf 'UTF8_%s\\n' '\xe4\xb8\xad\xe5\x8d\x88\xe4\xb8\xad\xe6\x96\x87'\r";
    static const char expected_cmd[] = "UTF8_\xe4\xb8\xad\xe5\x8d\x88\xe4\xb8\xad\xe6\x96\x87";
    c1_terminal_session session;
    char output[8192];

    expect(c1_descendants_adopt() == 0, "test adopts terminal supervisor");
    expect(unsetenv("LANG") == 0 && unsetenv("LC_CTYPE") == 0 &&
               setenv("LC_ALL", "C", 1) == 0,
           "simulate embedded rootfs without UTF-8 locale via LC_ALL=C");

    c1_terminal_init(&session);
    expect(c1_terminal_start(&session, 49, 19) == C1_STATUS_OK,
           "start real Bash PTY session under LC_ALL=C");
    expect(wait_output(&session, geteuid() == 0 ? "# " : "$ ", output, sizeof(output)),
           "shell reached initial prompt without locale error hang");

#ifdef IUTF8
    {
        struct termios tio;
        expect(tcgetattr(session.master_fd, &tio) == 0 && (tio.c_iflag & IUTF8) != 0,
               "PTY slave enables IUTF8 termios flag");
    }
#endif

    expect(c1_terminal_write(&session, sample_zh, sizeof(sample_zh) - 1U) == C1_STATUS_OK,
           "write UTF-8 Chinese bytes to PTY");
    expect(wait_output(&session, sample_zh, output, sizeof(output)),
           "Readline echoes complete UTF-8 Chinese bytes under LC_ALL=C");
    expect(strstr(output, "----") == NULL,
           "Readline does not corrupt UTF-8 bytes into ---- via 7-bit convert-meta");

    expect(c1_terminal_write(&session, command_zh, sizeof(command_zh) - 1U) == C1_STATUS_OK,
           "execute shell command with UTF-8 Chinese argument");
    expect(wait_output(&session, expected_cmd, output, sizeof(output)),
           "shell preserves UTF-8 Chinese argument verbatim");

#ifdef C1_TERMINAL_IDLE_BLOB_HEADER
    expect(wait_idle_close(&session),
           "Readline 8-bit PROMPT_COMMAND setup preserves automatic shutdown idle detection");
#endif

    c1_terminal_stop(&session);
    if (failures != 0) return 1;
    puts("Terminal UTF-8 tests passed: IUTF8, Readline 8-bit passthrough under LC_ALL=C, idle contract preserved.");
    return 0;
}
