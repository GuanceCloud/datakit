---
title     : 'Customize Dialtesting'
summary   : 'Customize your dialtesting task with local configurations'
tagsGroup: 'Observability Tools'
tags:
  - 'NETWORK'
  - 'SYNTHETIC MONITORING'
  - 'LOG'
__int_icon      : 'icon/dialtesting'
dashboard :
  - desc  : 'N/A'
    path  : '-'
monitor   :
  - desc  : 'N/A'
    path  : '-'
---

In some cases, you may not be able to connect to SAAS's dialing task service. In this case, we can define the dialing task through the local JSON file.

## Configuration {#config}

### Configure Collector {#config-inputs}
<!-- markdownlint-disable MD046 -->
=== "Host Installation"

    Go to the `conf.d/network` directory under the DataKit installation directory, copy `dialtesting.conf.sample` and name it `dialtesting.conf`. Examples are as follows:
    
    ```toml
    [[inputs.dialtesting]]
      server = "file://</path/to/your/local.json>"
    
      # Note: Taking Linux as an example, assuming your json directory is /some/path/my.json, then the
      # server should be written as file:///some/path/my.json

      # Browser dial testing is enabled by default. Set browser engine and executable path when needed.
      [inputs.dialtesting.browser]
        engine = "lightpanda"
        engine_path = "/usr/local/bin/lightpanda"
        max_concurrency = 10
    
      # Note that the following tag suggestions are filled in one by one (do not modify the tag key here), so that the complete dialing test results can be displayed on the page.
      [inputs.dialtesting.tags] 
        country  = "<specify-datakit-country>"  # Countries where DataKit is deployed
        province = "<specify-datakit-province>" # Provices where DataKit is deployed
        city     = "<specify-datakit-city>"     # Cities where DataKit is deployed
        isp      = "<specify-datakit-ISP>"      # Specify the network service provider where DataKit is located
        region   = "<your-region>"              # You can specify a region name at will
    ```

=== "Kubernetes"

    The collector can now be turned on by [ConfigMap injection collector configuration](../datakit/datakit-daemonset-deploy.md#configmap-setting).
<!-- markdownlint-enable MD046 -->
---

The specific country/region and ISP selection can be selected as shown in the following figure (note that you don't really create a new "self-built node", just provide an alternative source here):

<figure markdown>
![Country, city and ISP selection](https://static.<<<custom_key.brand_main_domain>>>/images/datakit/dialtesting-select-country-city-isp.png){ width="800" }
</figure>

### Configure the Dial Test Task {#config-task}

At present, the dialing test task supports HTTP, TCP, ICMP, WEBSOCKET, SSL, GRPC, BROWSER and MULTI types. The JSON format is as follows:

```json
{
  "<Dial Test Type>": [
    {Dial test task 1},
    {Dial test task 2},
       ...
    {Dial test task n},
  ]
}
```

The following is a specific dialing test example:

```json
{
  "HTTP": [
    {
      "name": "baidu-json-test",
      "method": "GET",
      "url": "http://baidu.com",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "schedule_type": "frequency",
      "frequency": "10s",
      "success_when_logic": "and",
      "success_when": [
        {
          "response_time": "1000ms",
          "header": {
            "Content-Type": [
              {
                "contains": "html"
              }
            ]
          },
          "status_code": [
            {
              "is": "200"
            }
          ]
        }
      ],
      "advance_options": {
        "protocol": "auto",
        "request_options": {
          "auth": {}
        },
        "request_body": {}
      },
      "update_time": 1645065786362746
    }
  ],
  "TCP": [
    {
      "name": "tcp-test",
      "host": "www.baidu.com",
      "port": "80",
      "status": "OK",
      "frequency": "10s",
      "success_when_logic": "or",
      "success_when": [
        {
          "response_time": [
            {
              "is_contain_dns": true,
              "target": "10ms"
            }
          ]
        }
      ],
      "update_time": 1641440314550918
    }
  ]
}
```

> After editing this JSON, it is recommended to find some（[online tools](https://www.json.cn/){:target="_blank"} or [this tool](https://jsonformatter.curiousconcept.com/#){:target="_blank"}）to verify that the JSON format is correct. If the JSON format is incorrect, the dialing test will not take effect.

After configuration, restart DataKit.

### Test Task Field Definition {#field-def}

The dialing task fields include "public fields" and "additional fields" for specific dialing tasks.

#### Public Field {#pub}

The public fields of dialing test tasks are defined as follows:

| Field                 | Type   | Whether Required | Description                                                                                 |
| :---                 | ---    | ---      | ---                                                                                  |
| `name`               | string | Y        | Dial test service name                                                                         |
| `status`             | string | Y        | Dial test service status, such as "OK"/"stop"                                                         |
| `frequency`          | string | Y        | Dial frequency                                                                             |
| `schedule_type`      | string | Y        | The execution type of the monitoring task, such as `frequency` or `crontab`, default is `frequency` |
| `crontab`            | string | N        | The `crontab` expression, such as `*/10 * * * *`, only valid when `schedule_type` is `crontab` |
| `success_when_logic` | string | N        | The logical relationship between success_when conditions, such as "and"/"or", defaults to "and"                             |
| `success_when`       | object | Y        | See below for details                                                                             |
| `advance_options`    | object | N        | See below for details                                                                             |
| `post_url`           | string | N        | Send the dialing test result to the workspace pointed by the Token, and if it is not filled in, send it to the workspace where the current DataKit is located |
| `tags_info`           | string | N        | Custom tags, such as `t1,t2` |
| `workspace_language`  | string | N        | Workspace language, such as `zh`，`en` |

> Note: `BROWSER` tasks are supported starting from DataKit [:octicons-tag-24: Version-2.1.0](../datakit/changelog-2026.md#cl-2.1.0) and run by default on Linux dialtesting nodes. Make sure Lightpanda is accessible at runtime. To disable them, set `[inputs.dialtesting.browser].enabled = false`; to limit concurrency, set `[inputs.dialtesting.browser].max_concurrency`. See [Browser Dialtesting](dialtesting_browser.md) for details.

#### HTTP Dial Test {#http}

Extra field:

| Field              | Type   | Whether Required | Description                                    |
| :---              | ---    | ---      | ---                                     |
| `method`          | string | Y        | HTTP request method                           |
| `url`             | string | Y        | Complete HTTP request address                   |

The overall JSON structure is as follows:

```json
{
  "HTTP": [
    {
      "name": "baidu-json-test",
      "method": "GET",
      "url": "http://baidu.com",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "10s",
      "success_when_logic": "and",
      "success_when": ...,
      "advance_options": ...
    },
    {
      ... another HTTP dialtesting
    }
  ]
}
```

##### `success_when` Definition {#http-success-when}

The judging conditions used to define the success of dialing test mainly include the following aspects:

- HTTP request returns body judgment（`body`）

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `is`              | string | N        | Whether the returned body is equal to the specified field                  |
| `is_not`          | string | N        | Whether the returned body is not equal to the specified field                 |
| `match_regex`     | string | N        | Whether the returned body contains a substring of the matching regular expression   |
| `not_match_regex` | string | N        | Whether the returned body does not contain a substring of the matching regular expression|
| `contains`        | string | N        | Whether the returned body contains the specified substring             |
| `not_contains`    | string | N        | Whether the returned body does not contain the specified substring           |

eg.

```json
"success_when": [
  {
    "body": [
      {
        "match_regex": "\\d\\d.*",
      }
    ]
  }
]
```

Here, `body` can configure multiple verification rules, and the relationship between them is determined by "success_when_logic". When it is configured as `and`, **if any rule is verified, it will be considered that the current dialing test failed**; When it is configured to `or`, **if any rule is verified, it will be considered that the current dialing test is successful**. The default is an `and` relationship. The following verification rules all follow this judgment principle.

> Note that the regular is escaped correctly here, and the actual regular expression in the example is `\d\d.*`.

- HTTP request returns header judgment (`header`)

| Field              | Type   | Whether Required | Description                                                       |
| :---              | ---    | ---      | ---                                                        |
| `is`              | string | N        | The header returned specifies whether the field is equal to the specified value                     |
| `is_not`          | string | N        | The header returned specifies whether the field is not equal to the specified value.                   |
| `match_regex`     | string | N        | The header returned specifies whether the field contains a substring of the matching regular expression.   |
| `not_match_regex` | string | N        | The header returned specifies whether the field does not contain a substring of the matching regular expression. |
| `contains`        | string | N        | The header returned specifies whether the field contains the specified substring.             |
| `not_contains`    | string | N        | The header returned specifies whether the field does not contain the specified substring.           |

for example:

```json
"success_when": [
  {
    "header": {
       "Content-Type": [
         {
           "contains": "html"
         }
       ]
    }
  }
]
```

Because there may be decisions for multiple types of headers, validation for multiple headers can also be configured here:

```json
"success_when": [
  {
    "header": {
       "Content-Type": [
         {
           "contains": "some-header-value"
         }
       ],

       "Etag": [
         {
           "match_regex": "\\d\\d-.*"
         }
       ]
    }
  }
]
```

- HTTP request returns status code (`status_code`)

| Field              | Type   | Whether Required | Description                                             |
| :---              | ---    | ---      | ---                                              |
| `is`              | string | N        | Whether the status code returned is equal to the specified field                   |
| `is_not`          | string | N        | Whether the status code returned is not equal to the specified field                 |
| `match_regex`     | string | N        | Whether the status code returned contains a substring of the matching regular expression   |
| `not_match_regex` | string | N        | Whether the status code returned does not contain a substring of the matching regular expression |
| `contains`        | string | N        | Whether the status code returned contains the specified substring             |
| `not_contains`    | string | N        | Whether the status code returned does not contain the specified substring           |

for example:

```json
"success_when": [
  {
    "status_code": [
      {
        "is": "200"
      }
    ]
  }
]
```

> For a certain URL dial test, its HTTP return is usually only one, so only one validation rule is generally configured here (although multiple array configurations are supported).

- HTTP request response time (`response_time`)

Only one time value can be filled in here. If the response time of the request is less than the specified value, the dialing test is judged to be successful, such as:

```json
"success_when": [
  {
    "response_time": "100ms"
  }
]
```

> Note that the time units specified here are `ns` (nanoseconds)/`us` (microseconds) /`ms` (milliseconds) /`s` (seconds) /`m` (minutes) /`h` (hours). For HTTP dial testing, `ms` units are generally used.

Several kinds of judgment basis listed above can be used in combination, and the relationship between them is determined by "success_when_logic". When it is configured as `and`, **if any rule is verified, it is considered that the current dialing test fails**; When it is configured to `or`, **if any rule is verified, it will be considered that the current dialing test is successful**; The default is an `and` relationship. Such as:

```json
"success_when": [
  {
    "response_time": "1000ms",
    "header": { HTTP header 相关判定 },
    "status_code": [ HTTP 状态码相关判定 ],
    "body": [ HTTP body 相关判定 ]
  }
]
```

##### `advance_options` Definition {#http-advance-options}

Advanced options are mainly used to adjust specific dialing behavior, mainly in the following aspects:

- HTTP Request Option (`request_options`）

| Field              | Type              | Whether Required | Description                       |
| :---              | ---               | ---      | ---                        |
| `follow_redirect` | bool              | N        | Whether redirect jump is supported         |
| `headers`         | map[string]string | N        | Specify a set of headers on an HTTP request |
| `cookies`         | string            | N        | Specify the requested Cookie          |
| `auth`            | object            | N        | Specify the authentication method of the request         |

Among them, `auth` only supports ordinary username and password authentication, which is defined as follows:

| Field       | Type   | Whether Required | Description       |
| :---       | ---    | ---      | ---        |
| `username` | string | Y        | User name     |
| `password` | string | Y        | User name and password |

`request_options` example:

```json
"advance_options": {
  "request_options": {
    "auth": {
        "username": "zhangsan",
        "password": "fawaikuangtu"
      },
    "headers": {
      "X-Prison-Breaker": "zhangsan",
      "X-Prison-Break-Password": "fawaikuangtu"
    },
    "follow_redirect": false
  },
}
```

- HTTP Request Body（`request_body`）

| Field        | Type   | Whether Required | Description                                    |
| :---        | ---    | ---      | ---                                     |
| `body_type` | string | N        | Body type, that is, the value of the request header `Content-Type` |
| `body`      | string | N        | Request Body                               |
| `form`      | map[string]string | N        | When the Content-Type is `multipart/form-data`, it is the form data of the request Body                     |

`request_body` example:

```json
"advance_options": {
  "request_body": {
    "body_type": "multipart/form-data",
    "body": "Fill in the request body, and pay attention to various complicated escapes here",
    "form": {
      "name": "file",
    }
  }
}
```

- HTTP Request Timeout (`request_timeout`)

HTTP request timeout is mainly used to adjust the timeout of the HTTP request. The default timeout is 60 seconds, and the timeout can be adjusted here.

`request_timeout` example:

```json
"advance_options": {
  "request_timeout": "60s",
}
```

- HTTP Protocol Version (`protocol`)

The HTTP request protocol version. The default value is `auto`. Available values:

| Value         | Description                                                                                                                                                 |
| :---          | :---                                                                                                                                                        |
| `auto`        | Default mode. `http://` uses HTTP/1.1; `https://` negotiates through `TLS/ALPN` and uses HTTP/2 when the server supports it, otherwise falls back to HTTP/1.1. It does not automatically try h2c or HTTP/3. |
| `http/1.1`    | Force HTTP/1.1 and do not try HTTP/2.                                                                                                                       |
| `http/2`      | Enable HTTP/2 with fallback. For `https://`, HTTP/2 is attempted through `ALPN` and falls back to HTTP/1.1 when unsupported; plain `http://` still uses HTTP/1.1 and does not use h2c. |
| `http/2-only` | Force HTTP/2. `https://` requires `ALPN` negotiation to `h2`; `http://` sends `cleartext` HTTP/2 with h2c prior knowledge. The task fails when the server does not support HTTP/2. |
| `http/3`      | Use HTTP/3, meaning `QUIC` + TLS. The server must support HTTP/3; proxy configuration is not supported currently.                                             |

`protocol` example:

```json
"advance_options": {
  "protocol": "http/3"
}
```

> Note: HTTP/3 does not support proxy configuration. If `protocol` is set to `http/3`, do not configure `proxy` at the same time.

- HTTP Request a Certificate (`certificate`)

| Field                              | Type   | Whether Required | Description             |
| :---                              | ---    | ---      | ---              |
| `ignore_server_certificate_error` | bool   | N        | Whether to ignore certificate errors |
| `private_key`                     | string | N        | key              |
| `certificate`                     | string | N        | Certificate             |
| `ca`                              | string | N        | Temporarily unused       |

`certificate` example:

```json
"advance_options": {
  "certificate": {
    "ignore_server_certificate_error": false,
    "private_key": "<your-private-key>",
    "certificate": "<your-certificate-key>"
  },
}
```

`private_key` example:

```txt
-----BEGIN PRIVATE KEY-----
MIIxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxNn+/x
9WKHZvRf3lbLY7GAR/emacU=
-----END PRIVATE KEY-----
```

Here is an example of `certificate`:

```txt
-----BEGIN CERTIFICATE-----
MIIxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxWDR/+
InEHyg==
-----END CERTIFICATE-----
```

Under Linux, this pair of keys can be generated by the following command:

```shell
openssl req -newkey rsa:2048 -x509 -sha256 -days 3650 -nodes -out example.crt -keyout example.key
```

- HTTP Request broker (`proxy`)

| Field      | Type              | Whether Required | Description                                 |
| :---      | ---               | ---      | ---                                  |
| `url`     | string            | N        | The URL of the proxy, such as `http://1.2.3.4:4321` |
| `headers` | map[string]string | N        | Specify a set of headers on an HTTP request           |

`proxy` example:

```json
"advance_options": {
  "request_options": {
    "proxy": {
      "url": "http://1.2.3.4:4321",
      "headers": {
        "X-proxy-header": "my-proxy-foobar"
      }
    }
  },
}
```

#### `post_script` Definition {#post_script}

`post_script` is a [Pipeline](../pipeline/use-pipeline/index.md) script used to evaluate the result of the test and extract variables from it.

##### inject variables {#inject-variables}

To facilitate the processing of HTTP responses by `post_script` and to enable the determination of test results and the extraction of variables, certain predefined variables can be utilized when composing the script. These are detailed as follows:

- `response`: the response object of the HTTP request

| Field              | Type   | Description                                    |
| :---              | ---    | ---                                     |
| `status_code`     | number | status code                           |
| `header`          | json | response header `{"header1": ["value1", "value2"]}`|
| `body`            | string | response body                           |

- `result`： the test result

| Field              | Type   | Description                                    |
| :---              | ---    | ---                                     |
| `is_failed`     | bool | failed or not                        |
| `error_message`     | string | error message                           |

- `vars`: the variable object to store the extracted variables

A JSON object where the key represents the variable name and the value represents the variable value. For example: `vars["token"] = "123"`

##### Example {#example}


```javascript

body = load_json(response["body"])

if body["code"] == "200" {
  result["is_failed"] = false
  vars["token"] = body["token"]
} else {
  result["is_failed"] = true
  result["error_message"] = body["message"]
}

```

In the above example, the response content is initially parsed into a JSON object using `load_json`. Subsequently, it checks whether the response status code is 200. If it is, the token from the response content is extracted and assigned to the variable `vars`. If the status code is not 200, the `is_failed` attribute of `result` is set to true, and the `error_message` is assigned the message from the response content.


#### TCP Dial Test {#tcp}

##### Extra Field {#tcp-extra}

| Field              | Type   | Whether Required | Description                                    |
| :---              | ---    | ---      | ---                                     |
| `host`          | string | Y        | TCP Host address                           |
| `port`             | string | Y        | TCP Port                    |
| `timeout`             | string | N        | TCP connection timeout                    |
| `message`       | string | N        | TCP message sent |

The complete JSON structure is as follows:

```json
{
  "TCP": [
    {
      "name": "tcp-test",
      "host": "www.baidu.com",
      "port": "80",
      "message": "hello",
      "timeout": "10ms",
      "enable_traceroute": true,
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "60s",
      "success_when_logic": "and",
      "success_when": [
        {
          "response_time":[ 
            {
              "is_contain_dns": true,
              "target": "10ms"
            }
          ],
          "response_message": [
              {
                  "is": "hello"
              }
          ],
          "hops": [
            {
              "op": "eq",
              "target": 20
            }
          ]
        }
      ]
    }
  ]
}
```

##### `success_when` Definition {#tcp-success-when}

- TCP Connection Outcome (`connection`)

TCP tasks can add `connection` assertions to `success_when`. They are combined with existing assertions using `success_when_logic` (`and` or `or`). For example, this configuration expects a refused connection:

```json
{
  "host": "example.com",
  "port": "8080",
  "timeout": "5s",
  "success_when_logic": "and",
  "success_when": [
    {"connection": [{"op": "eq", "target": "refused"}]}
  ]
}
```

`op` accepts `eq` (equal) or `ne` (not equal). `target` accepts `established`, `refused`, or `timeout` (during connection establishment). DNS failures, DNS timeouts, unreachable networks, cancellation, message I/O errors, and traceroute execution errors fail the task even when an `or` assertion matches.

An omitted, null, or empty `connection` array means no connection assertion and retains the existing TCP behavior. Operators, targets, and invalid elements in nonempty arrays are still validated. For tasks with nonempty connection assertions, a `response_message` assertion fails when no response was received, then participates in the normal AND/OR aggregation. A missing response is not evaluated as an empty string that could satisfy a negative message assertion.

Tasks containing a `connection` assertion use cancellable DNS resolution. DNS and connection establishment share the `timeout` budget (default `10s`); dialing uses only the remaining time. Message I/O after establishment stays outside this budget and retains its independent 30-second deadline. Traceroute retains its separate configuration. Historical tasks without a `connection` assertion retain their existing resolver, timing, and connection failure rules. Missing connection timing fails response-time assertions instead of being treated as zero.

Results add `connection_status` (the actual connection outcome, empty when an execution error prevents a connection outcome) and `effective_timeout` (the timeout in effect, in microseconds). `connection_error`, `message_error`, and `traceroute_error` record errors from each phase. An expected refusal or timeout can have a nonempty `connection_error` while assertions produce `status=OK` and `success=1`. `response_time` includes the elapsed connection attempt time for refused and timed-out connections; `response_time_with_dns` also includes DNS time.

- TCP Response Time Determination (`response_time`)

`response_time` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                                       |
| :---              | ---    | ---      | ---                                                        |
| `target`          | string | Y        | Determining whether the response time is less than the value                     |
| `is_contain_dns`  | bool | N        | Indicates whether the response time includes DNS resolution time                     |


```json
"success_when": [
  {
    "response_time": [
      {
        "is_contain_dns": true,
        "target": "10ms"
      }
    ]
  }
]
```

- Return a message decision (`response_message`）

`response_message` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                                |
| :---              | ---    | ---      | ---                                                 |
| `is`              | string | N        | Whether the returned message is equal to the specified field                   |
| `is_not`          | string | N        | Whether the returned message is not equal to the specified field                 |
| `match_regex`     | string | N        | Whether the returned message contains a substring of the matching regular expression   |
| `not_match_regex` | string | N        | Whether the returned message does not contain a substring of the matching regular expression |
| `contains`        | string | N        | Whether the returned message contains the specified substring             |
| `not_contains`    | string | N        | Whether the returned message does not contain the specified substring           |

for example:

```json
"success_when": [
  {
    "response_message": [
      {
        "is": "reply",
      }
    ]
  }
]
```

- Network hop count (`hops`)

`hops` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `op`              | string | Y        | Compare relation, retrievable `eq(=),lt(<),leq(<=),gt(>),geq(>=)`|
| `target`          | float | Y        | Decision value                 |


```json
"success_when": [
  {
    "hops": [
      {
        "op": "eq",
        "target": 20
      }
    ]
  }
]
```


#### ICMP Dial Test {#icmp}

##### Extra Field {#icmp-extra}

| Field              | Type   | Whether Required | Description                                    |
| :---              | ---    | ---      | ---                                     |
| `host`            | string | Y        | Host address                           |
| `packet_count`    | int |   N         | Number of ICMP packets sent  
| `timeout`             | string | N    | Connection timeout

The complete JSON structure is as follows:

``` json
{
  "ICMP": [
    {
      "name": "icmp-test",
      "host": "www.baidu.com",
      "timeout": "10ms",
      "packet_count": 3,
      "enable_traceroute": true,
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "10s",
      "success_when_logic": "and",
      "success_when": [
        {
          "response_time": [
            {
              "func": "avg",
              "op": "leq",
              "target": "50ms"
            }
          ],
          "packet_loss_percent": [
            {
              "op": "leq",
              "target": 20
            }
          ],
          "hops": [
            {
              "op": "eq",
              "target": 20
            }
          ],
          "packets": [
            {
              "op": "geq",
              "target": 1
            }
          ]
        }
      ]
    }
  ]
}
```

##### `success_when` Definition {#icmp-success-when}

- ICMP packet loss rate (`packet_loss_percent`)

Fill in the specific value as an array object, and each object parameter is as follows:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `op`              | string | Y        | Compare relationship retrievable `eq(=),lt(<),leq(<=),gt(>),geq(>=)`|
| `target`          | float | Y        | Decision value                 |

```json
"success_when": [
  {
    "packet_loss_percent": [
      {
        "op": "leq",
        "target": 20
      }
    ]
  }
]
```

- ICMP response time (`response_time`)

Fill in the specific time as an array object, and each object parameter is as follows:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `func`            | string | Y        | Statistical type, take the value `avg,min,max,std`|
| `op`              | string | Y        | Comparison relation, take value `eq(=),lt(<),leq(<=),gt(>),geq(>=)`|
| `target`          | string | Y        | Decision value                 |

```json
"success_when": [
  {
     "response_time": [
        {
          "func": "avg",
          "op": "leq",
          "target": "50ms"
        }
      ],
  }
]
```

- Network hop count (`hops`)

`hops` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `op`              | string | Y        | Compare relationships, retrievable `eq(=),lt(<),leq(<=),gt(>),geq(>=)`|
| `target`          | float | Y        | Decision value                 |


```json
"success_when": [
  {
    "hops": [
      {
        "op": "eq",
        "target": 20
      }
    ]
  }
]
```

- Number of packets grabbed (`packets`)

`packets` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `op`              | string | Y        | Compare relationship retrievable `eq(=),lt(<),leq(<=),gt(>),geq(>=)`|
| `target`          | float | Y        | Decision value                 |


```json
"success_when": [
  {
    "packets": [
      {
        "op": "eq",
        "target": 20
      }
    ]
  }
]
```

#### WEBSOCKET Dial Test {#ws}

##### Extra Field {#ws-extra}

| Field              | Type   | Whether Required | Description                                    |
| :---              | ---    | ---      | ---                                     |
| `url`          | string | Y        | Websocket connection address, such as ws://localhost:8080  |
| `message`       | string | Y        | Websocket message sent after successful connection                |

The complete JSON structure is as follows:

```json
{
  "WEBSOCKET": [
    {
      "name": "websocket-test",
      "url": "ws://localhost:8080",
      "message": "hello",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "10s",
      "success_when_logic": "and",
      "success_when": [
        {
          "response_time": [
            {
              "is_contain_dns": true,
              "target": "10ms"
            }
          ],
          "response_message": [
            {
              "is": "hello1"
            }
          ],
          "header": {
            "status": [
              {
                "is": "ok"
              }
            ]
          }
        }
      ],
      "advance_options": {
        "request_options": {
          "timeout": "10s",
          "headers": {
            "x-token": "aaaaaaa",
            "x-header": "111111"
          }
        },
        "auth": {
          "username": "admin",
          "password": "123456"
        }
      }
    }
  ]
}
```

##### `success_when` Definition {#ws-success-when}

- Response time judgment (`response_time`)

`response_time` is an array object with the following parameters for each object:

| Field             | Type   | Whether Required | Description                              |
| :---             | ---    | ---      | ---                               |
| `target`         | string | Y        | Determining whether the response time is less than the value          |
| `is_contain_dns` | bool   | N        | Indicates whether the response time includes DNS resolution time |


```json
"success_when": [
  {
    "response_time": [
      {
        "is_contain_dns": true,
        "target": "10ms"
      }
    ]
  }
]
```

- Return a message decision (`response_message`）

`response_message` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                                |
| :---              | ---    | ---      | ---                                                 |
| `is`              | string | N        | Whether the returned message is equal to the specified field                   |
| `is_not`          | string | N        | Whether the returned message is not equal to the specified field                 |
| `match_regex`     | string | N        | Whether the returned message contains a substring of the matching regular expression   |
| `not_match_regex` | string | N        | Whether the returned message does not contain a substring of the matching regular expression |
| `contains`        | string | N        | Whether the returned message contains the specified substring             |
| `not_contains`    | string | N        | Whether the returned message does not contain the specified substring           |

for example:

```json
"success_when": [
  {
    "response_message": [
      {
        "is": "reply",
      }
    ]
  }
]
```

- Request to return header judgment（`header`）

`header` is a dictionary type object whose value for each object element is an array object with the following parameters:

| Field              | Type   | Whether Required | Description                                                       |
| :---              | ---    | ---      | ---                                                        |
| `is`              | string | N        | The header returned specifies whether the field is equal to the specified value                     |
| `is_not`          | string | N        | The header returned specifies whether the field is not equal to the specified value                   |
| `match_regex`     | string | N        | The header returned specifies whether the field contains a substring of the matching regular expression  |
| `not_match_regex` | string | N        | The header returned specifies whether the field does not contain a substring of the matching regular expression |
| `contains`        | string | N        | The header returned specifies whether the field contains the specified substring             |
| `not_contains`    | string | N        | The header returned specifies whether the field does not contain the specified substring           |

for example:

```json
"success_when": [
  {
    "header": {
       "Status": [
         {
           "is": "ok"
         }
       ]
    }
  }
]
```

##### `advance_options` Definition {#ws-advance-options}

- Request option (`request_options`)

| Field              | Type              | Whether Required | Description                       |
| :---              | ---               | ---      | ---                        |
| `timeout` | string              | N        | Connection timeout         |
| `headers` | map[string]string | N        |  Specify a set of headers on request |

```json
"advance_options": {
  "request_options": {
    "timeout": "30ms",
    "headers": {
      "X-Token": "xxxxxxxxxx"
    }
  },
}
```

- Authentication information (`auth`)

Support for common user name and password authentication (Basic access authentication)。

| Field       | Type   | Whether Required | Description       |
| :---       | ---    | ---      | ---        |
| `username` | string | Y        | user name     |
| `password` | string | Y        | user name and password |

```json
"advance_options": {
  "auth": {
    "username": "admin",
    "password": "123456"
  },
}
```

#### SSL Dial Test {#ssl}

SSL dial testing checks the TLS handshake, certificate validity, certificate subject/issuer, and TLS protocol version of a target host. Results are reported as the `ssl_dial_testing` metric.

##### Extra Field {#ssl-extra}

| Field                             | Type   | Whether Required | Description                                                                  |
| :---                              | ---    | ---      | ---                                                                           |
| `host`                            | string | Y        | Target host, such as `example.com`                                            |
| `port`                            | string | Y        | Target port, such as `443`                                                    |
| `server_name`                     | string | N        | Server name used for TLS SNI and certificate verification. Defaults to `host` |
| `timeout`                         | string | N        | Timeout for TCP connection and TLS handshake. Default is `10s`                |
| `ignore_server_certificate_error` | bool   | N        | Whether to skip server certificate verification. Default is `false`           |

The complete JSON structure is as follows:

```json
{
  "SSL": [
    {
      "name": "ssl-test",
      "host": "example.com",
      "port": "443",
      "server_name": "example.com",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "1m",
      "timeout": "10s",
      "ignore_server_certificate_error": false,
      "success_when_logic": "and",
      "success_when": [
        {
          "response_time": "1s",
          "ssl_cert_expires_in_days": [
            {
              "op": "gt",
              "target": 7
            }
          ],
          "tls_version": [
            {
              "is_not": "TLS1.0"
            }
          ]
        }
      ]
    }
  ]
}
```

##### `success_when` Definition {#ssl-success-when}

- Response time judgment (`response_time`)

`response_time` is a duration string, such as `1s` or `500ms`. The condition passes when the actual response time is lower than this value.

```json
"success_when": [
  {
    "response_time": "1s"
  }
]
```

- Certificate remaining-days judgment (`ssl_cert_expires_in_days`)

`ssl_cert_expires_in_days` is an array object with the following parameters for each object:

| Field    | Type   | Whether Required | Description                                       |
| :---     | ---    | ---      | ---                                                |
| `op`     | string | Y        | Comparison operator, supports `eq/lt/leq/gt/geq`   |
| `target` | number | Y        | Target value in days                              |

```json
"success_when": [
  {
    "ssl_cert_expires_in_days": [
      {
        "op": "gt",
        "target": 7
      }
    ]
  }
]
```

- Certificate expiration-time judgment (`ssl_cert_not_after`)

`ssl_cert_not_after` is an array object with the same parameters as `ssl_cert_expires_in_days`. The compared value is the certificate expiration time as a Unix microsecond timestamp.

```json
"success_when": [
  {
    "ssl_cert_not_after": [
      {
        "op": "gt",
        "target": 1767225600000000
      }
    ]
  }
]
```

- Certificate subject, issuer, and TLS version judgment (`subject`, `issuer`, `tls_version`)

These fields are array objects with the following parameters for each object:

| Field             | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                               |
| `is`              | string | N        | Whether the value equals the specified value      |
| `is_not`          | string | N        | Whether the value does not equal the specified value |
| `contains`        | string | N        | Whether the value contains the specified string   |
| `not_contains`    | string | N        | Whether the value does not contain the specified string |
| `match_regex`     | string | N        | Whether the value matches the specified regex     |
| `not_match_regex` | string | N        | Whether the value does not match the specified regex |

```json
"success_when": [
  {
    "subject": [
      {
        "contains": "example.com"
      }
    ],
    "issuer": [
      {
        "not_contains": "Self-Signed"
      }
    ],
    "tls_version": [
      {
        "is_not": "TLS1.0"
      }
    ]
  }
]
```

##### Reported Metric {#ssl-measurement}

SSL dial testing reports the `ssl_dial_testing` metric. Main fields are as follows:

| Field                        | Type   | Description                                        |
| :---                         | ---    | ---                                                |
| `response_time`              | int    | TCP connection and TLS handshake duration, in microseconds |
| `tls_handshake_time`         | int    | TLS handshake duration, in microseconds            |
| `tls_version`                | string | TLS protocol version                               |
| `ssl_cert_subject`           | string | Certificate subject                                |
| `ssl_cert_issuer`            | string | Certificate issuer                                 |
| `ssl_cert_not_before`        | int    | Certificate not-before time as a Unix microsecond timestamp |
| `ssl_cert_not_after`         | int    | Certificate not-after time as a Unix microsecond timestamp |
| `ssl_cert_expires_in_days`   | int    | Remaining valid days of the certificate            |
| `success`                    | int    | Whether the test succeeded. `1` means success, `-1` means failure |
| `fail_reason`                | string | Failure reason                                     |
| `message`                    | string | Result message                                     |

Main tags include `name`, `dest_host`, `dest_port`, `dest_ip`, `server_name`, `status`, and `proto`. If the TCP connection or TLS handshake fails before a certificate is collected, certificate-related `success_when` checks are not evaluated.

#### GRPC Dial Test {#grpc}

##### Extra Field {#grpc-extra}

| Field              | Type   | Whether Required | Description                                    |
| :---              | ---    | ---      | ---                                     |
| `server`          | string | Y        | gRPC server address, such as `localhost:50051`   |
| `post_script`     | string | N        | Pipeline script for result judgment   |

> Note: gRPC dial testing only supports unary RPC, streaming RPC is not supported.

The complete JSON structure is as follows:

```json
{
  "GRPC": [
    {
      "name": "grpc-test",
      "server": "localhost:50051",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "5m",
      "success_when_logic": "and",
      "success_when": [
        {
          "body": [
            {
              "contains": "success"
            }
          ],
          "response_time": "500ms"
        }
      ],
      "advance_options": {
        "request_options": {
          "request_timeout": "10s",
          "metadata": {
            "x-token": "test-token"
          },
          "proto_files": {
            "protofiles": {
               "greeter.proto": "syntax = \"proto3\";\n\npackage greeter;\n\noption go_package = \"datakittest/grpc/pb\";\n\nimport \"pb/common.proto\";\n\nservice Greeter {\n  rpc SayHello (HelloRequest) returns (common.result) {}\n}\n\nmessage HelloRequest {\n  string name = 1;\n}",
               "pb/common.proto": "syntax = \"proto3\";\n\npackage common;\n\noption go_package = \"datakittest/grpc/pb\";\n\nmessage result {\n    int32 code = 1;\n    string msg = 2;\n}"
            },
            "full_method": "greeter.Greeter/SayHello",
            "request": "{\"name\": \"world\"}"
          }
        },
        "certificate": {
          "ignore_server_certificate_error": false
        }
      },
      "post_script": "..."
    }
  ]
}
```

##### `success_when` Definition {#grpc-success-when}

- gRPC Response Body Judgment (`body`)

`body` is an array object with the following parameters for each object:

| Field              | Type   | Whether Required | Description                                                |
| :---              | ---    | ---      | ---                                                 |
| `is`              | string | N        | Whether the returned body is equal to the specified field                      |
| `is_not`          | string | N        | Whether the returned body is not equal to the specified field                    |
| `match_regex`     | string | N        | Whether the returned body contains a substring of the matching regular expression      |
| `not_match_regex` | string | N        | Whether the returned body does not contain a substring of the matching regular expression    |
| `contains`        | string | N        | Whether the returned body contains the specified substring                |
| `not_contains`    | string | N        | Whether the returned body does not contain the specified substring              |

for example:

```json
"success_when": [
  {
    "body": [
      {
        "contains": "success"
      }
    ]
  }
]
```

- gRPC Response Time Judgment (`response_time`)

Fill in a specific time value. If the response time of the request is less than the specified value, the dialing test is judged to be successful, such as:

```json
"success_when": [
  {
    "response_time": "1000ms"
  }
]
```

> Note that the time units specified here are `ns` (nanoseconds)/`us` (microseconds) /`ms` (milliseconds) /`s` (seconds) /`m` (minutes) /`h` (hours). For gRPC dial testing, `ms` or `s` units are generally used.

##### `advance_options` Definition {#grpc-advance-options}

- Request Option (`request_options`)

| Field              | Type              | Whether Required | Description                                                       |
| :---              | ---               | ---      | ---                                                        |
| `request_timeout` | string            | N        | Request timeout, default is 30s                                      |
| `metadata`        | map[string]string | N        | gRPC request metadata (metadata)                               |
| `proto_files`     | object            | N        | Discover methods through proto files (choose one of `proto_files`, `reflection`, `health_check`) |
| `reflection`      | object            | N        | Discover methods through gRPC reflection (choose one of `proto_files`, `reflection`, `health_check`) |
| `health_check`    | object            | N        | Use gRPC health check service (choose one of `proto_files`, `reflection`, `health_check`) |

`proto_files` object definition:

| Field          | Type                | Whether Required | Description                                    |
| :---          | ---                 | ---      | ---                                     |
| `protofiles`  | map[string]string   | Y        | Proto file content, key is the file reference path (main file is the file name, imported files must match the path in the import statement), value is the file content |
| `full_method` | string              | Y        | Full method name, format is `ServiceName/MethodName` |
| `request`     | string              | N        | Request body in JSON format                        |

`reflection` object definition:

| Field          | Type   | Whether Required | Description                                    |
| :---          | ---    | ---      | ---                                     |
| `full_method` | string | Y        | Full method name, format is `ServiceName/MethodName` |
| `request`     | string | N        | Request body in JSON format                        |

`health_check` object definition:

| Field      | Type   | Whether Required | Description                    |
| :---      | ---    | ---      | ---                     |
| `service` | string | N        | Service name to check, empty means check the entire service        |

`request_options` example:

```json
"advance_options": {
  "request_options": {
    "request_timeout": "10s",
    "metadata": {
      "x-token": "test-token",
    },
    "proto_files": {
      "protofiles": {
        "greeter.proto": "syntax = \"proto3\";\n\npackage greeter;\n\noption go_package = \"datakittest/grpc/pb\";\n\nimport \"pb/common.proto\";\n\nservice Greeter {\n  rpc SayHello (HelloRequest) returns (common.result) {}\n}\n\nmessage HelloRequest {\n  string name = 1;\n}",
        "pb/common.proto": "syntax = \"proto3\";\n\npackage common;\n\noption go_package = \"datakittest/grpc/pb\";\n\nmessage result {\n    int32 code = 1;\n    string msg = 2;\n}"
      },
      "full_method": "greeter.Greeter/SayHello",
      "request": "{\"name\": \"world\"}"
    }
  }
}
```

Or use reflection:

> Note: Using reflection requires the gRPC server to enable [gRPC Server Reflection](https://github.com/grpc/grpc/blob/master/doc/server-reflection.md){:target="_blank"} service.

```json
"advance_options": {
  "request_options": {
    "reflection": {
      "full_method": "greeter.Greeter/SayHello",
      "request": "{\"name\": \"world\"}"
    }
  }
}
```

Or use health check:

> Note: Using health check requires the gRPC server to implement the [gRPC Health Checking Protocol](https://github.com/grpc/grpc/blob/master/doc/health-checking.md){:target="_blank"} service.

```json
"advance_options": {
  "request_options": {
    "health_check": {
      "service": "my-service"
  }
}
```

- Certificate Configuration (`certificate`)

| Field                              | Type   | Whether Required | Description                                    |
| :---                              | ---    | ---      | ---                                     |
| `ignore_server_certificate_error` | bool   | N        | Whether to skip server certificate verification (do not verify the validity of the server certificate)                  |
| `private_key`                     | string | N        | Client private key (for mTLS)                 |
| `certificate`                     | string | N        | Client certificate (for mTLS)                 |
| `ca`                              | string | N        | CA certificate (for verifying server certificate)           |

`certificate` example:

```json
"advance_options": {
  "certificate": {
    "ignore_server_certificate_error": false,
    "ca": "<your-ca-cert>",
    "private_key": "<your-private-key>",
    "certificate": "<your-certificate>"
  }
}
```

- Security Options (`secret`)

| Field                  | Type | Whether Required | Description                     |
| :---                  | ---  | ---      | ---                      |
| `not_save`            | bool | N        | Whether not to save response body content     |

`secret` example:

```json
"advance_options": {
  "secret": {
    "not_save": true
  }
}
```

#### `post_script` Definition {#grpc-post-script}

`post_script` is a [Pipeline](../pipeline/use-pipeline/index.md) script used to evaluate the result of the test.

Inject Variables

To facilitate the processing of gRPC responses by `post_script` and to enable the determination of test results, certain predefined variables can be utilized when composing the script. These are detailed as follows:

- `response`: Response object

| Field      | Type   | Description         |
| :---      | ---    | ---          |
| `body`    | string | Response content (JSON format string) |

- `result`： Test result

| Field           | Type   | Description     |
| :---           | ---    | ---      |
| `is_failed`    | bool   | Failed or not |
| `error_message` | string | Error message |

Example

```javascript

body = load_json(response["body"])

if body["message"] == "Hello world" {
  result["is_failed"] = false
} else {
  result["is_failed"] = true
  result["error_message"] = "Unexpected response"
}

```

In the above example, the response content (`response["body"]`) is initially parsed into a JSON object using `load_json`. Subsequently, it checks whether the message field in the response is "Hello world". If it is, the `is_failed` attribute of `result` is set to false. If the message is not "Hello world", the `is_failed` attribute of `result` is set to true, and the `error_message` is assigned the error message.

#### Multi-Step Dial Test {#multi}

[:octicons-tag-24: Version-1.68.0](../datakit/changelog-2025.md#cl-1.68.0)

Multi-step dial testing allows you to define a sequence of dial test steps that are executed in order. It supports HTTP requests and wait operations, and can pass variables between steps.

Additional fields:

| Field        | Type   | Whether Required | Description                                      |
| :---        | ---    | ---      | ---                                       |
| `steps`     | array  | Y        | List of dial test steps, must contain at least one step            |

The overall JSON structure is as follows:

```json
{
  "MULTI": [
    {
      "name": "multi-step-test",
      "status": "OK",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "frequency": "10s",
      "steps": [
        {
          "type": "http",
          "name": "step1",
          "task": "{\"name\": \"step1\", \"method\": \"GET\", \"url\": \"http://api.example.com/resource\", \"post_script\": \"vars[\\\"token\\\"] = \\\"token_value\\\"\"}",
          "allow_failure": false,
          "retry": {
            "retry": 3,
            "interval": 1000
          },
          "extracted_vars": [
            {
              "name": "token",
              "field": "token",
              "secure": false
            }
          ]
        },
        {
          "type": "wait",
          "name": "step2",
          "value": 5
        },
        {
          "type": "http",
          "name": "step3",
          "task": "{\"name\": \"step3\", \"method\": \"POST\", \"url\": \"http://127.0.0.1:9000?token={{`{{token}}`}}\", \"post_script\":\"result[\\\"is_failed\\\"]=true\"}",
          "allow_failure": false
        }
      ]
    }
  ]
}
```

##### `steps` Definition {#multi-steps}

`steps` is an array of dial test steps. Each step can be one of the following two types:

- HTTP Step (`type: "http"`)

   | Field              | Type   | Whether Required | Description                                      |
   | :---              | ---    | ---      | ---                                       |
   | `type`            | string | Y        | Step type, must be `http`                   |
   | `name`            | string | Y        | Step name                                  |
   | `task`            | string | Y        | JSON string of the HTTP dial test task               |
   | `allow_failure`   | bool   | N        | Whether to allow the step to fail, default is `false`            |
   | `retry`           | object | N        | Retry configuration, see below for details                        |
   | `extracted_vars`  | array  | N        | List of extracted variables for use in subsequent steps      |

- Wait Step (`type: "wait"`)

   | Field              | Type   | Whether Required | Description                                      |
   | :---              | ---    | ---      | ---                                       |
   | `type`            | string | Y        | Step type, must be `wait`                   |
   | `name`            | string | Y        | Step name                                  |
   | `value`           | int    | Y        | Wait time in seconds                        |
   | `allow_failure`   | bool   | N        | Whether to allow the step to fail, default is `false`            |

##### `retry` Definition {#multi-retry}

Retry configuration is used to set the retry strategy when a step fails.

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `retry`           | int    | Y        | Number of retries, must be between 0-5                 |
| `interval`        | int    | Y        | Retry interval in milliseconds, must be between 0-5000  |

##### `extracted_vars` Definition {#multi-extracted-vars}

Extract variables from the `vars` defined in the HTTP `post_script` for template substitution in subsequent steps.

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `name`            | string | Y        | Variable name used for template substitution in subsequent steps          |
| `field`           | string | Y        | Variable name defined in `vars`    |
| `secure`          | bool   | N        | Whether it is a secure variable. Secure variables will not be displayed in results  |

#### BROWSER Dial Test {#browser}

BROWSER dial testing runs browser scripts through the embedded browser runner and reports the result as the `browser_dial_testing` metric. The `browser_config` field is a YAML string.

Extra field:

| Field              | Type   | Whether Required | Description                                      |
| :---              | ---    | ---      | ---                                       |
| `browser_config`  | string | Y        | Browser dial script as a YAML string               |
| `advance_options` | object | N        | Advanced options        |
| `retry_options`   | object | N        | Retry configuration                                  |

The overall JSON structure is as follows:

```json
{
  "BROWSER": [
    {
      "name": "browser-homepage",
      "post_url": "https://<your-dataway-host>?token=<your-token>",
      "status": "OK",
      "frequency": "1m",
      "schedule_type": "frequency",
      "browser_config": "name: homepage\ntarget: https://example.com\ntimeout_ms: 30000\nsteps:\n  - name: open homepage\n    action: goto\n  - name: check title\n    action: assert_title\n    contains: Example\n",
      "advance_options": {
        "screenshot_on_failure": true
      }
    }
  ]
}
```

##### `browser_config` Definition {#browser-config}

`browser_config` is a YAML string. Common fields include:

| Field        | Type   | Whether Required | Description                                      |
| :---         | ---    | ---      | ---                                       |
| `name`       | string | N        | Browser script name                            |
| `target`     | string | N        | Default target URL, used when a `goto` step does not specify a URL    |
| `timeout_ms` | int    | N        | Browser dial timeout in milliseconds            |
| `tags`       | object | N        | Custom tags                                |
| `steps`      | array  | Y        | Browser execution steps                            |

`steps` can contain actions and assertions such as `goto`, `wait_for_url`, `assert_title`, `assert_url`, and `assert_text`. `wait_for_url` and assertions poll until `contains`, `equals`, or `text` matches. A configured step `timeout_ms` takes precedence; otherwise the script timeout applies. DataKit uses a 60-second default step timeout.

##### Screenshot Support {#browser-screenshot}

Set `advance_options.screenshot_on_failure` to `true` to capture a PNG when a browser step fails. DataKit uploads the screenshot and records its metadata in `steps[].screenshot`. Lightpanda produces a text-oriented semantic rendering rather than a pixel-perfect Chrome screenshot. Browser startup failures, process exits, and overall task timeouts may not leave a live session to capture.

Lightpanda HTTP proxy precedence is: task `advance_options.proxy_url` > `proxy_url` in `browser_config` > dialtesting node `[inputs.dialtesting.browser].proxy_url`. See [Private Network and Proxy](dialtesting_browser.md#private-network-and-proxy).

### Template Function Usage Instructions {#template-func}

[:octicons-tag-24: Version-1.80.0](../datakit/changelog.md#cl-1.80.0)

When defining a monitoring task, you are allowed to embed template variables in strings.

#### Function List {#template-func-list}

The following template functions are currently supported:

- `timestamp` function: Generate a timestamp
  
  Returns the timestamp of the current UTC time, supporting multiple time units (`s`, `ms`, `us`, `ns`). It returns `0` by default (when the unit parameter is invalid).
  
  Usage example:
  
  ```go
  {{"{{ timestamp \"ns\" }}"}} //1754379375400790109
  ```

- `date` function: Format time string
  
  Returns the string of the current local time according to the specified format, supporting two definition formats (`rfc3339`, `iso8601`).
  
  Usage examples:
  
  ```go
  {{"{{ date \"rfc3339\" }}"}} // 2006-01-02T15:04:05Z07:00
  {{"{{ date \"iso8601\" }}"}} // 2006-01-02T15:04:05Z
  ```

- `urlencode` function: URL encoding
  
  Performs URL encoding on the input string (in compliance with the `application/x-www-form-urlencoded` specification), which is used to handle special characters in URLs.
  
  Usage example:
  
  ```go
  {{"{{ urlencode \"hello world\" }}"}} // hello+world
  ```

#### Instructions for Nested Use of Functions {#template-func-description}

Template functions support nested use, which means the return value of one function can be used as the parameter of another function.

Usage example:

```go
{{"{{ urlencode (date \"iso8601\") }}"}} // 2006-01-02T15%3A04%3A05Z
```
