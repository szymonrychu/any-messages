package messagestest_test

import (
	"reflect"
	"testing"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/messages/messagestest"
)

func TestFakeHasAFuncFieldPerMethod(t *testing.T) {
	svc := reflect.TypeFor[messages.Service]()
	fake := reflect.TypeFor[messagestest.Fake]()
	for i := range svc.NumMethod() {
		name := svc.Method(i).Name
		f, ok := fake.FieldByName(name + "Func")
		if !ok || f.Type.Kind() != reflect.Func || f.Type.NumIn() != svc.Method(i).Type.NumIn() || f.Type.NumOut() != svc.Method(i).Type.NumOut() {
			t.Errorf("no matching %sFunc field", name)
		}
	}
}
