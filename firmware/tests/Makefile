# The firmware's tests on a computer. Usage: make -C firmware/tests
# test_crypto needs mbedtls 3 (apt install libmbedtls-dev).
FLAGS = -Wall -Wextra -g -fsanitize=address,undefined

all: test test_crypto
	./test
	./test_crypto

test: test.cpp logring.o $(wildcard ../*.h)
	$(CXX) -std=c++17 $(FLAGS) -o $@ test.cpp logring.o

logring.o: ../logring.c ../logring.h
	$(CC) -std=c11 $(FLAGS) -c -o $@ $<

test_crypto: test_crypto.c ../crypto.c ../crypto.h
	$(CC) -std=c11 $(FLAGS) -o $@ test_crypto.c ../crypto.c -lmbedcrypto

clean:
	rm -f test test_crypto logring.o

.PHONY: all clean
