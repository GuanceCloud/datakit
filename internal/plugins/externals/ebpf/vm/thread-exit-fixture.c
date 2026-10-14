// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// Copyright 2021-present Guance, Inc.
// Keep a worker alive after the group leader terminates via pthread_exit.
// Build a static fixture and pass its path as DK_EBPF_TEST_LEADER_EXIT_BIN.
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>
void *worker(void *p){usleep(50000);puts("WORKER_READY");fflush(stdout);char c;read(0,&c,1);return NULL;}
int main(){pthread_t thread;pthread_create(&thread,NULL,worker,NULL);pthread_exit(NULL);}
