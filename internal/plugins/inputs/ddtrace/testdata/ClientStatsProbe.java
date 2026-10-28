// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

import datadog.context.ContextScope;
import datadog.trace.api.GlobalTracer;
import datadog.trace.api.interceptor.MutableSpan;
import datadog.trace.api.interceptor.TraceInterceptor;
import datadog.trace.bootstrap.instrumentation.api.AgentSpan;
import datadog.trace.bootstrap.instrumentation.api.AgentTracer;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.Collection;

public class ClientStatsProbe {
  public static void main(String[] args) throws Exception {
    GlobalTracer.get().addTraceInterceptor(new TraceInterceptor() {
      public int priority() { return 9876; }
      public Collection<? extends MutableSpan> onTraceComplete(Collection<? extends MutableSpan> spans) {
        for (MutableSpan span : spans) {
          if ("client".equals(span.getTag("span.kind"))) {
            span.setOperationName("probe.client");
            System.out.println("PROBE " + span.getDurationNano() + " " + span.isError());
          }
        }
        return spans;
      }
    });
    for (int i = 0; i < 20; i++) {
      AgentSpan parent = AgentTracer.startSpan("datakit-probe", "probe.root");
      if ("forced".equals(args[1])) {
        parent.setTag("manual.keep", true);
      }
      try (ContextScope scope = AgentTracer.activateSpan(parent)) {
        HttpURLConnection connection = (HttpURLConnection) new URL(args[0] + "/order/" + i).openConnection();
        int status = connection.getResponseCode();
        try (java.io.InputStream stream = status >= 400 ? connection.getErrorStream() : connection.getInputStream()) {
          while (stream.read() != -1) {}
        }
        connection.disconnect();
      } finally {
        parent.finish();
      }
    }
    Thread.sleep(12000);
  }
}
