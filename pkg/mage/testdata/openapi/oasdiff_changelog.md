# API Changelog 1.4.0 vs. 1.5.0


## API Changes

### GET /admin/v1/stats
- :warning: API path removed without deprecation


### GET /v1/users
- :warning: the `items/age` response's property `type` changed from `integer` to `string` for status `200`
- :warning: removed the required property `items/email` from the response with the `200` status
- :warning: changed the pattern of the `query` request parameter `filter` from `^[a-z]+$` to `^[a-z0-9]+$`
-  removed the optional property `items/nickname` from the response with the `200` status


### GET /v1/users/{id}
- :warning: the `age` response's property `type` changed from `integer` to `string` for status `200`
- :warning: removed the required property `email` from the response with the `200` status
-  API operation id `getUser` removed and replaced with `fetchUser`
-  removed the optional property `nickname` from the response with the `200` status




## Info
-  the API version changed from `1.4.0` to `1.5.0`
