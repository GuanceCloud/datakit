// Isolated QEMU fixture: native OpenSSL ABI and plaintext vectored I/O.
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <openssl/err.h>
#include <openssl/ssl.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/sendfile.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <sys/wait.h>
#include <unistd.h>
static void fail(const char *s)
{
    perror(s);
    ERR_print_errors_fp(stderr);
    exit(1);
}
static int bind_listener(int port)
{
    int fd = socket(AF_INET, SOCK_STREAM, 0), one = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    inet_pton(AF_INET, "10.23.0.1", &a.sin_addr);
    if (bind(fd, (void *)&a, sizeof(a)) || listen(fd, 32))
        fail("listen");
    return fd;
}
static int dial(int port)
{
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    inet_pton(AF_INET, "10.23.0.1", &a.sin_addr);
    if (connect(fd, (void *)&a, sizeof(a)))
        fail("connect");
    return fd;
}
static const char response[] = "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nOK";
static void run_tls(int extended, int bio)
{
    int port = 18443 + extended * 2 + bio, server = bind_listener(port);
    pid_t child = fork();
    if (child < 0)
        fail("fork");
    if (child == 0)
    {
        SSL_CTX *ctx = SSL_CTX_new(TLS_server_method());
        if (!ctx || SSL_CTX_use_certificate_file(ctx, "/tls/cert.pem", SSL_FILETYPE_PEM) != 1 ||
            SSL_CTX_use_PrivateKey_file(ctx, "/tls/key.pem", SSL_FILETYPE_PEM) != 1)
            fail("certificate");
        int fd = accept(server, NULL, NULL);
        SSL *ssl = SSL_new(ctx);
        if (bio)
            SSL_set_bio(ssl, BIO_new_socket(fd, BIO_NOCLOSE), BIO_new_socket(fd, BIO_NOCLOSE));
        else if (SSL_set_fd(ssl, fd) != 1)
            fail("ssl_set_fd");
        // Flush client ciphertext before plaintext arrives, exercising slow
        // handshakes beyond the collector's cross-CPU reorder interval.
        if (!extended && !bio)
            sleep(1);
        if (SSL_accept(ssl) != 1)
            fail("SSL_accept");
        char buf[8192];
        size_t n = 0;
        if (extended)
        {
            if (SSL_read_ex(ssl, buf, sizeof(buf), &n) != 1)
                fail("SSL_read_ex");
        }
        else
        {
            int ret = SSL_read(ssl, buf, sizeof(buf));
            if (ret <= 0)
                fail("SSL_read");
            n = ret;
        }
        while (n < 4063)
        {
            size_t extra = 0;
            if (extended)
            {
                if (SSL_read_ex(ssl, buf + n, sizeof(buf) - n, &extra) != 1)
                    fail("SSL_read_ex_body");
            }
            else
            {
                int ret = SSL_read(ssl, buf + n, (int)(sizeof(buf) - n));
                if (ret <= 0)
                    fail("SSL_read_body");
                extra = ret;
            }
            n += extra;
        }
        usleep(3000);
        if (extended)
        {
            size_t written;
            if (SSL_write_ex(ssl, response, sizeof(response) - 1, &written) != 1 ||
                written != sizeof(response) - 1)
                fail("SSL_write_ex");
        }
        else if (SSL_write(ssl, response, sizeof(response) - 1) != (int)sizeof(response) - 1)
            fail("SSL_write");
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        close(fd);
        close(server);
        _exit(0);
    }
    close(server);
    int fd = dial(port);
    SSL_CTX *ctx = SSL_CTX_new(TLS_client_method());
    SSL *ssl = SSL_new(ctx);
    SSL_set_verify(ssl, SSL_VERIFY_NONE, NULL);
    if (bio)
        SSL_set_bio(ssl, BIO_new_socket(fd, BIO_NOCLOSE), BIO_new_socket(fd, BIO_NOCLOSE));
    else
        SSL_set_fd(ssl, fd);
    if (SSL_connect(ssl) != 1)
        fail("SSL_connect");
    char req[4063];
    memset(req, 'x', sizeof(req));
    const char *header = "POST /native-tls HTTP/1.1\r\nHost: "
                         "native.test\r\nContent-Length: 3987\r\n\r\n";
    size_t head = strlen(header);
    size_t body = sizeof(req) - head;
    int header_size = snprintf(req, sizeof(req),
                               "POST /native-tls HTTP/1.1\r\nHost: "
                               "native.test\r\nContent-Length: %zu\r\n\r\n",
                               body);
    if (header_size < 0 || (size_t)header_size >= sizeof(req))
        fail("request header size");
    head = (size_t)header_size;
    memset(req + head, 'x', sizeof(req) - head);
    if (extended)
    {
        size_t n;
        if (SSL_write_ex(ssl, req, sizeof(req), &n) != 1 || n != sizeof(req))
            fail("SSL_write_ex_client");
    }
    else if (SSL_write(ssl, req, sizeof(req)) != sizeof(req))
        fail("SSL_write_client");
    char buf[4096] = {0};
    size_t n;
    if (extended)
    {
        if (SSL_read_ex(ssl, buf, sizeof(buf), &n) != 1)
            fail("SSL_read_ex_client");
    }
    else if (SSL_read(ssl, buf, sizeof(buf)) <= 0)
        fail("SSL_read_client");
    SSL_free(ssl);
    SSL_CTX_free(ctx);
    close(fd);
    int status;
    waitpid(child, &status, 0);
    if (status)
        fail("TLS child");
    printf("TLS_CASE_OK ex=%d bio=%d bytes=4063\n", extended, bio);
}

static ssize_t message_io(int fd, struct iovec *iov, int count, int receive, int legacy, int flags)
{
    struct msghdr msg = {.msg_iov = iov, .msg_iovlen = count};
#ifdef __i386__
    if (legacy)
    {
        unsigned long args[] = {fd, (unsigned long)&msg, flags};
        return syscall(SYS_socketcall, receive ? 17 : 16, args);
    }
#else
    (void)legacy;
#endif
    return receive ? recvmsg(fd, &msg, flags) : sendmsg(fd, &msg, flags);
}
static void run_vector(int mode)
{
    const char *label = mode == 0 ? "vector" : mode == 1 ? "message" : "socketcall";
    int server = bind_listener(18480 + mode);
    pid_t child = fork();
    if (child < 0)
        fail("fork");
    char request[512];
    int request_size = snprintf(request, sizeof(request),
                                "GET /%s-a HTTP/1.1\r\nHost: native.test\r\n\r\nGET /%s-b "
                                "HTTP/1.1\r\nHost: native.test\r\n\r\n",
                                label, label);
    if (child == 0)
    {
        int fd = accept(server, NULL, NULL);
        char a[2], b[2048];
        struct iovec v[] = {{a, sizeof(a)}, {b, sizeof(b)}};
        if (mode && message_io(fd, v, 2, 1, mode == 2, MSG_PEEK) <= 0)
            fail("recvmsg peek");
        ssize_t total = 0;
        while (total < request_size)
        {
            ssize_t n = mode ? message_io(fd, v, 2, 1, mode == 2, 0) : readv(fd, v, 2);
            if (n <= 0)
                fail("vector receive");
            total += n;
        }
        usleep(3000);
        char both[128];
        int n = snprintf(both, sizeof(both), "%s%s", response, response);
        struct iovec reply[] = {{both, 2}, {both + 2, n - 2}};
        if ((mode ? message_io(fd, reply, 2, 0, mode == 2, 0) : writev(fd, reply, 2)) != n)
            fail("vector responses");
        close(fd);
        close(server);
        _exit(0);
    }
    close(server);
    int fd = dial(18480 + mode);
    struct iovec v[] = {{request, 2}, {request + 2, request_size - 2}};
    if ((mode ? message_io(fd, v, 2, 0, mode == 2, 0) : writev(fd, v, 2)) != request_size)
        fail("vector send");
    char buf[4096] = {0};
    ssize_t total = 0;
    while (total < 2 * (int)(sizeof(response) - 1))
    {
        struct iovec reply[] = {{buf, 2}, {buf + 2, sizeof(buf) - 2}};
        ssize_t n = mode ? message_io(fd, reply, 2, 1, mode == 2, 0) : readv(fd, reply, 2);
        if (n <= 0)
            fail("vector receive responses");
        total += n;
    }
    close(fd);
    int status;
    waitpid(child, &status, 0);
    if (status)
        fail("vector child");
    printf("VECTOR_CASE_OK mode=%s requests=2\n", label);
}

#define CONCURRENT_REQUESTS 128
static void *concurrent_writer(void *arg)
{
    int *fd_id = arg;
    for (int i = fd_id[1]; i < CONCURRENT_REQUESTS; i += 4)
    {
      // Leave a live keep-alive socket idle beyond userspace expiry while
      // unrelated NAT traffic advances the retirement watermark.
      if (i == CONCURRENT_REQUESTS / 2 + fd_id[1]) {
        const char *idle = getenv("L7_IDLE_SECONDS");
        if (idle != NULL && atoi(idle) > 0)
          sleep((unsigned int)atoi(idle));
      }
        char request[128];
        int n = snprintf(request, sizeof(request),
                         "GET /concurrent-%d HTTP/1.1\r\nHost: native.test\r\n\r\n", i);
        if (write(fd_id[0], request, n) != n)
            fail("concurrent write");
    }
    return NULL;
}
static void run_concurrent(void)
{
    int listener = bind_listener(18490);
    pid_t child = fork();
    if (child < 0)
        fail("concurrent fork");
    if (!child)
    {
        int fd = accept(listener, NULL, NULL), count = 0;
        size_t pending = 0;
        char data[512];
        while (count < CONCURRENT_REQUESTS)
        {
            size_t room = sizeof(data) - pending - 1;
            if (room == 0)
                fail("concurrent request too long");
            ssize_t n = read(fd, data + pending, room < 128 ? room : 128);
            if (n <= 0)
                fail("concurrent receive");
            pending += n;
            data[pending] = 0;
            char *end;
            while ((end = strstr(data, "\r\n\r\n")))
            {
                int id = -1;
                if (sscanf(data, "GET /concurrent-%d HTTP/1.1", &id) != 1 || id < 0 ||
                    id >= CONCURRENT_REQUESTS)
                    fail("concurrent request framing");
                char reply[128];
                int length =
                    snprintf(reply, sizeof(reply), "HTTP/1.1 %d Test\r\nContent-Length: 0\r\n\r\n",
                             200 + id % 4);
                if (write(fd, reply, length) != length)
                    fail("concurrent response");
                count++;
                size_t consumed = (size_t)(end + 4 - data);
                pending -= consumed;
                memmove(data, data + consumed, pending);
                data[pending] = 0;
            }
        }
        close(fd);
        _exit(0);
    }
    close(listener);
    int fd = dial(18490), args[4][2];
    pthread_t writers[4];
    for (int i = 0; i < 4; i++)
    {
        args[i][0] = fd;
        args[i][1] = i;
        if (pthread_create(&writers[i], NULL, concurrent_writer, args[i]))
            fail("concurrent thread");
    }
    char data[512];
    size_t pending = 0;
    int count = 0;
    while (count < CONCURRENT_REQUESTS)
    {
        size_t room = sizeof(data) - pending - 1;
        if (room == 0)
            fail("concurrent response too long");
        ssize_t n = read(fd, data + pending, room < 128 ? room : 128);
        if (n <= 0)
            fail("concurrent read responses");
        pending += n;
        data[pending] = 0;
        char *end;
        while ((end = strstr(data, "\r\n\r\n")))
        {
            count++;
            size_t consumed = (size_t)(end + 4 - data);
            pending -= consumed;
            memmove(data, data + consumed, pending);
            data[pending] = 0;
        }
    }
    for (int i = 0; i < 4; i++)
        if (pthread_join(writers[i], NULL))
            fail("concurrent join");
    close(fd);
    int status;
    if (waitpid(child, &status, 0) < 0 || status)
        fail("concurrent child");
    printf("CONCURRENT_CASE_OK requests=%d\n", CONCURRENT_REQUESTS);
}

int main(int argc, char **argv)
{
    signal(SIGPIPE, SIG_IGN);
    setvbuf(stdout, NULL, _IONBF, 0);
    SSL_library_init();
    // Keep both DSOs mapped during the library discovery interval.
    sleep(argc > 1 ? atoi(argv[1]) : 40);
    if (getenv("L7_WAIT_READY") != NULL)
    {
        int ready = 0;
        for (int attempt = 0; attempt < 120; attempt++)
        {
            if (access("/tmp/l7-ready", F_OK) == 0 &&
                (getenv("API_STATE_PRESSURE") == NULL ||
                 strcmp(getenv("API_STATE_PRESSURE"), "1") != 0 ||
                 access("/tmp/api-pressure-done", F_OK) == 0))
            {
                ready = 1;
                break;
            }
            sleep(1);
        }
        if (!ready)
        {
            fprintf(stderr, "L7_FIXTURE_FAILED: TLS probes or pressure recovery were not ready\n");
            return 1;
        }
    }
    for (int ex = 0; ex < 2; ex++)
        for (int bio = 0; bio < 2; bio++)
            run_tls(ex, bio);
    run_vector(0);
    run_vector(1);
#ifdef __i386__
    run_vector(2);
#endif
    run_concurrent();
    puts("L7_FIXTURE_DONE");
    return 0;
}
